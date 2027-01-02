// Package whycopy is the central explanation catalog for the
// error-explanations cluster (spec §6.4 amendment 1, ADR-110
// amendment 1). Each entry maps an RFC 7807 stable code to the
// customer-facing hint/why/fix prose that the CLI's 3-5 line
// renderer prints, plus an optional docs URL override and an
// optional per-code observed-value renderer.
//
// Why a central package: the prose is the load-bearing UX for
// retention; it must be reviewable in one place, table-driven
// tested, and tripwire-protected. Detection sites (commit 7-13
// of the cluster) attach hint/why/fix via WithHint/WithWhy/WithFix
// from the With chain methods — but the prose body lives here so
// the wording is consistent across every emit site.
//
// Modelled on pkg/statefuldenylist.Set: a static, table-driven
// catalog keyed by stable RFC 7807 code, with table-driven test
// coverage. The tripwire TestEveryCodeHasWhycopyEntry
// (cmd/gregale/lint_tripwires_test.go) fails the build if a new
// Code… constant is added in pkg/api/errors.go without a matching
// row here.
//
// Decorate is the single entry point; it copies the catalog row
// into the supplied *Problem. Detection sites should call Decorate
// right after the constructor so the wire Problem carries the
// full hint/why/fix/relevant_logs block on every code path.
package whycopy

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// Render is one row of the catalog. The fields are the customer-facing
// prose for one RFC 7807 stable code; Decorate copies them onto the
// supplied Problem. DocURL overrides Problem.DocsURL when non-empty;
// in practice the constructor's WithDocs call wins because Decorate
// runs after the constructor.
type Render struct {
	// Title overrides Problem.Title when non-empty. Most codes leave
	// this empty so the constructor's stable title wins.
	Title string
	// Hint is the single short next-action line shown on the CLI's
	// 3-5 line renderer. Mirrors SecretHint's shape — one line.
	Hint string
	// Why is the human-readable cause with the observed value. May be
	// multi-line (≤ 512 bytes; CLI tripwire enforces).
	Why string
	// Fix is the prescriptive remediation (1-3 lines).
	Fix string
	// DocsURL overrides Problem.DocsURL when non-empty.
	DocsURL string
	// Observed, when non-nil, returns the (why, fix) pair templated
	// with the observed value at detection time. Called by Decorate
	// when the caller supplies an observed value; nil = use the
	// static Why/Fix verbatim. The renderer must not mutate the
	// catalog's Render, so Observed returns strings, not *Problem.
	Observed func(observed any) (why, fix string)
}

// ReleaseTaskLeaseExpired is the app-task failure code schedd's sweep records
// when a running task's worker lease expires: the command started and its
// outcome is unknown (ADR-1448 amendment 1 calls it uncertain).
const ReleaseTaskLeaseExpired = "lease_expired"

const (
	executionModeConflictWhy = "a worker must keep running without listening on a port, and a job must run to completion without serving; at startup your app did the other thing (the detail shows the port it bound or the code it exited with)"
	executionModeConflictFix = "• set `execution_mode` in gregale.yaml to match the app: `request` or `service` for a server, `worker` for a long-running consumer, `job` for a run-to-completion task\n• or change the start command so the process matches the mode you declared"
)

// ProjectServiceModeConflict is the observed value for a project service's
// CodeExecutionModeConflict: the service's repository name and the conflict
// vmmd reported. A service deployed as a worker that listens gets the
// Compose fix instead of the gregale.yaml one (ADR-20261029120000).
type ProjectServiceModeConflict struct {
	Service  string
	Conflict api.ExecutionModeConflict
}

// SnapshotCaptureTimeout is the observed value for a
// CodeStageSnapshotPrepareTimeout whose app booted and passed its health
// check, and whose first snapshot capture then ran out of its budget.
type SnapshotCaptureTimeout struct {
	Budget time.Duration
}

// catalog is the static explanation table. Order does not matter;
// lookup is map-based. Adding a new code → add a row here.
// Tripwire: TestEveryCodeHasWhycopyEntry in
// cmd/gregale/lint_tripwires_test.go pins 1:1 membership.
var catalog = map[string]Render{
	api.CodeAppNotListening: {
		Title: "No process listening on $PORT",
		Hint:  "your app isn't accepting traffic on the port we expect",
		Why:   "the wake readiness probe found no listener on $PORT after the wake timeout — either nothing is bound, or your listener bound to a different port/address",
		Fix:   "• make sure your app listens on process.env.PORT\n• if your app must use a fixed port, declare it: hosting.port in gregale.yaml\n• if you bind manually, bind to 0.0.0.0 not 127.0.0.1\n• a bot or queue consumer that serves no HTTP is a worker: set `execution_mode: worker` in gregale.yaml (Hobby plan and up)\n• run `gregale doctor` to scan your source for bind issues",
		Observed: func(observed any) (why, fix string) {
			if observed == nil {
				return "", ""
			}
			if mismatch, ok := observed.(PortMismatch); ok {
				return fmt.Sprintf("the app listens on port %s, but Gregale sends requests to port %s ($PORT)", mismatch.Listens, mismatch.Routed),
					fmt.Sprintf("• listen on $PORT (%s), or\n• declare the port the app uses: `hosting.port: %s` in gregale.yaml, or overrides.port for an image deployment", mismatch.Routed, mismatch.Listens)
			}
			port, _ := observed.(string)
			if port == "" {
				return "", ""
			}
			return fmt.Sprintf("readiness probe dialed :%s and got no listener; your app is not bound to that port, or it bound to a different address.", port),
				"• check `app.listen(process.env.PORT)` or equivalent in your framework\n• if you bind manually, the bind address must be 0.0.0.0 (not 127.0.0.1)\n• run `gregale doctor` for a source-side preflight"
		},
	},
	api.CodeAppLoopbackBound: {
		Title: "Application bound to loopback",
		Hint:  "your app is listening on 127.0.0.1 — gateway traffic can't reach it",
		Why:   "the characterization probe found your listener bound to 127.0.0.1; the per-VM bridge forwards requests to 10.0.0.2, so loopback-only binds never receive traffic even though the readiness probe passed",
		Fix:   "• bind to 0.0.0.0 (or '::') not 127.0.0.1\n• if you use Express: `app.listen(PORT, '0.0.0.0')`\n• if you use FastAPI: `uvicorn --host 0.0.0.0`",
	},
	api.CodeAppArchMismatch: {
		Title: "Unsupported CPU architecture",
		Hint:  "your binary won't run on this control plane",
		Why:   "the build VM tried to exec your binary and the kernel returned ENOEXEC; the host runs linux/amd64 but your binary targets a different architecture (most commonly darwin/arm64 from a Mac dev box)",
		Fix:   "• if Go: `GOOS=linux GOARCH=amd64 go build`\n• if Rust: `cargo build --target x86_64-unknown-linux-gnu`\n• if a binary tarball: rebuild on linux/amd64 (or use a multi-arch base image)",
	},
	api.CodeEnvVarMissing: {
		Title: "Missing environment variable",
		Hint:  "your code references an env var we haven't been given",
		Why:   "the preflight scanner found a reference to $ENV_VAR_NAME in your source that is not declared in the app's env config; the runtime would crash on first access",
		Fix:   "• `gregale env push --app <app-slug> -f .env` for non-secret values\n• `gregale env set --app <app-slug> ENV_VAR_NAME=<value>` for sensitive values\n• add a source fallback or declare it optional when absence is intentional",
		Observed: func(observed any) (why, fix string) {
			if observed == nil {
				return "", ""
			}
			name, _ := observed.(string)
			if name == "" {
				return "", ""
			}
			return fmt.Sprintf("source references $%s but it is not declared in the app's env config.", name),
				fmt.Sprintf("• `gregale env push --app <app-slug> -f .env` (add %s=... to .env)\n• or `gregale env set --app <app-slug> %s=<value>`\n• if absence is intentional, add a source fallback or list %s under optional in `.gregale/env.json`", name, name, name)
		},
	},
	api.CodeAppHealthzUnauthorized: {
		Title: "Health endpoint returning 401",
		Hint:  "your /healthz is gated behind auth — we treat that as 'down'",
		Why:   "the liveness probe hit /healthz and got 401 (or 403); after 3 consecutive 401s we flip the deployment to failed because we can't distinguish 'the app is up but the healthz path is gated' from 'the app is down'",
		Fix:   "• expose /healthz without auth (or at /healthz-public, configured via healthcheck_path)\n• if your framework auths every route by default, add an unauthenticated /healthz route",
	},
	api.CodeAppRuntimeOOM: {
		Title: "Container out of memory",
		Hint:  "your app used more than its RAM limit and was killed",
		Why:   "the cgroup memory controller killed the process because it exceeded memory.max (plan + 8 MB); the kernel OOM-killer fired inside the microVM",
		Fix:   "• raise the app's memory: `gregale app <app> --ram <MB>` (your account plan sets the per-app maximum)\n• trim in-memory state (caches, buffers, large request bodies held in memory)",
		Observed: func(observed any) (why, fix string) {
			if observed == nil {
				return "", ""
			}
			// Workspace type for the observed payload: (peak MB, plan
			// cap MB). Engine.DestroyForWorkloadOOMFailure emits this
			// struct when stamping the deployment row.
			//
			// The +8 MB is api.PerVMOverheadMB — the in-VM cgroup
			// memory.max is set to planMB + 8 to cover the small
			// daemon overhead the kernel charges to the same leaf.
			v, ok := observed.(struct{ PeakMB, PlanMB int })
			if !ok {
				return "", ""
			}
			// The VM's RAM is the app's plan RAM, and the guest kernel and
			// init use part of it, so a small app is killed with its own peak
			// well under the plan figure. "Killed at 76 MB (plan cap 128 MB)"
			// with "raise to at least 84 MB" read as a contradiction
			// (deploy-path probe 2026-11-21, R4-2: gunicorn apps at 128 MB).
			if v.PeakMB > 0 && v.PeakMB < v.PlanMB {
				return fmt.Sprintf("your app's processes reached %d MB and the microVM ran out of memory: its %d MB also holds the guest kernel and runtime, which leave a small app noticeably less than its plan figure",
						v.PeakMB, v.PlanMB),
					fmt.Sprintf("• raise the app's memory, e.g. `gregale app <app> --ram %d` (your account plan sets the per-app maximum)\n• trim startup memory (fewer worker processes, lazy imports)",
						OOMSuggestedRAMMB(v.PeakMB, v.PlanMB))
			}
			return fmt.Sprintf("the cgroup memory controller killed the process at %d MB (plan cap %d MB + 8 MB overhead); the kernel OOM-killer fired inside the microVM",
					v.PeakMB, v.PlanMB),
				fmt.Sprintf("• raise the app's memory from %d MB to at least %d MB, e.g. `gregale app <app> --ram %d` (your account plan sets the per-app maximum)\n• trim in-memory state (caches, buffers, large request bodies held in memory)",
					v.PlanMB, v.PeakMB+8, OOMSuggestedRAMMB(v.PeakMB, v.PlanMB))
		},
	},
	api.CodeDepInstallFailed: {
		Title: "Dependency installation failure",
		Hint:  "the build VM couldn't install your dependencies",
		Why:   "the build VM ran your dependency install step (npm install / pip install / go mod download / etc.) and it exited non-zero; the failure is in the build log",
		Fix:   "• check the build log for the failing command (`gregale logs <slug> --deployment <id>`)\n• most often: lockfile pins an incompatible version, or a private registry credential is missing",
		Observed: func(observed any) (why, fix string) {
			if observed == nil {
				return "", ""
			}
			pkg, _ := observed.(string)
			if pkg == "" {
				return "", ""
			}
			return fmt.Sprintf("%s install exited non-zero; the build log shows the failing command and the package manager's error.", pkg),
				fmt.Sprintf("• run `%s install` locally to reproduce\n• if a lockfile pins an incompatible version, update it\n• if a private registry is involved, check that credentials are in `gregale secrets`", pkg)
		},
	},
	api.CodeAppStartupTimeout: {
		Title: "Application startup timeout",
		Hint:  "your app didn't become ready in time",
		Why:   "the application did not satisfy its configured readiness check before the startup deadline; the app's startup deadline (`startup_deadline_s` in gregale.yaml, `--startup-deadline-s` on deploy) controls this window, while its idle timeout controls parking",
		// Every later cold boot gets the same deadline (H12-10,
		// ADR-20261114120000), so name the plan windows rather than an
		// open-ended "raise the deadline" (Hunt 14 H14-4).
		// A server on a hard-coded port never answers the probe and prints
		// nothing, so the timeout was all the customer saw (prod
		// 2026-11-19: listen(8081) under PORT=3000).
		Fix: "• make the server listen on the PORT environment variable (the deploy output's `listener:` line shows the port Gregale probes); a hard-coded port never becomes ready\n• check `gregale logs <slug>` for startup failures and verify the configured readiness check\n• listen first and defer expensive initialization: " + startupWindowCopy("answer", "every later cold boot gets the same window"),
	},
	api.CodeAppStartupCrash: {
		Title: "Application exited during startup",
		Hint:  "your app crashed before it became ready",
		Why:   "your app's process exited before it accepted traffic, after any restarts its restart policy allows",
		Fix:   "• read what it printed with the logs command in the detail (`gregale logs <slug> --since 30m`); the build log does not have it\n• run the start command locally with the same environment to reproduce\n• check that every required env var and secret is set (`gregale env list --app <slug>`)",
		Observed: func(observed any) (why, fix string) {
			crash, ok := observed.(StartupCrash)
			if !ok {
				return "", ""
			}
			return StartupCrashCause(crash)
		},
	},
	api.CodeDeployFailed: {
		Hint: "Gregale could not finish preparing this deployment",
		Why:  "a step after the source was accepted failed, before the new release took traffic; the error message names the step",
		Fix:  "• if the message names something in your image or configuration, fix it and deploy again\n• otherwise deploy again; nothing was changed on the release that is serving\n• if it repeats, contact support with the deployment id",
	},
	api.CodeFunctionInitFailed: {
		Title: "Function init failed",
		Hint:  "your function's init hook failed before it became ready",
		Why:   "init runs in every worker before the worker is ready, so the deployment is not snapshotted with setup half done; it threw, and its error is in the detail (an init that never finishes fails as app_startup_timeout instead)",
		Fix:   "• read the error in the detail (`gregale logs <slug>` has the full startup log)\n• run the function with `gregale dev --local` to reproduce\n• keep init to setup that can finish within the startup deadline, and check every env var and secret it reads is set",
	},
	api.CodeFunctionHandlerNotFound: {
		Title: "Function handler not found",
		Hint:  "this app is a function, and its source has no handler file",
		Why:   "a function app runs a handler file its runtime calls for each request (handler.js for Node, handler.py for Python); the build looked for it at the path in the detail and found no file there. A repository that starts its own HTTP server, or has a Dockerfile, is a web app rather than a function",
		Fix:   "• if the source runs its own server or has a Dockerfile, deploy it as a new web app: choose Web app or API when creating it in the dashboard, or run `gregale deploy --app --name <new-slug>`\n• otherwise add the handler file at that path, or name yours with `--handler` as a path from the source root, such as `--handler api/index.js` (a .js or .mjs file for Node, .py for Python); a value like handler.handler keeps the default file",
	},
	api.CodeExecutionModeConflict: {
		Title: "Execution mode conflict",
		Hint:  "your app did not behave like its execution mode",
		Why:   executionModeConflictWhy,
		Fix:   executionModeConflictFix,
		Observed: func(observed any) (why, fix string) {
			conflict, ok := observed.(ProjectServiceModeConflict)
			if !ok || conflict.Service == "" || !conflict.Conflict.ListeningWorker() {
				return executionModeConflictWhy, executionModeConflictFix
			}
			port := conflict.Conflict.Port
			return fmt.Sprintf("nothing in the repository showed that other services call %q, so it was deployed as a background worker, but it listens on port %d; a worker must not listen", conflict.Service, port),
				fmt.Sprintf("• if other services call it, give it `expose: [\"%d\"]` in Compose and list it in their depends_on, or set a caller's variable to its URL (http://%s:%d); the next deploy runs it as a service (ADR-20261029120000)\n• if it is a background worker, stop it from listening on a port", port, conflict.Service, port)
		},
	},
	api.CodeStatelessOnlyViolation: {
		Title: "Stateless-only platform",
		Hint:  "this app shape needs persistent storage we don't provide",
		Why:   "the deploy shape (or resolved base image) is a stateful one: apps park to snapshots and keep no data on local disk between wakes — a Dockerfile with VOLUME, a database file (SQLite, Postgres or Redis data) inside a top-level data/ or db/ directory, or a known stateful base image (postgres/redis/etc.)",
		Fix:   "• put a Postgres database in Gregale managed PostgreSQL (`gregale add postgres --app <slug>`, Hobby plan and up), which sets DATABASE_URL on the app\n• put files in object storage (`gregale add bucket <name> --app <slug>`)\n• for other datastores use a hosted service (Upstash, MongoDB Atlas, PlanetScale) and wire credentials via `gregale secrets`\n• if you need a quick start, `gregale init --template=s3-uploader` shows the pattern",
	},
	// ADR-117 §Production-ready follow-on: per-stage failure
	// codes. The renderer (pkg/dashboard/stages.StageFailureHTML)
	// reads these via Decorate when a stage row is failed AND the
	// deployment row's ErrorCode is one of the CodeStage* set.
	// Cluster-A tripwire (TestEveryCodeHasWhycopyEntry) covers
	// these via the clusterCodes slice in cmd/gregale/lint_tripwires_test.go.
	api.CodeStageSourceDownloadFailed: {
		Title: "Source download failed",
		Hint:  "the build VM could not fetch your repository tarball",
		Why:   "the source_ref / image-source fetch from your git provider or OCI registry returned a non-2xx after the configured retries; the build VM never started",
		Fix:   "• verify the repo / image is public or the install token is valid (`gregale deploys status <id>` shows the full error)\n• for private repos, re-authorize the GitHub App installation\n• if your git provider is having an incident, retry after a few minutes",
	},
	api.CodeStageDependencyRestoreFailed: {
		Title: "Dependencies restore failed",
		Hint:  "your package manager install step exited non-zero inside the build VM",
		Why:   "the build VM's `npm ci` / `pip install -r requirements.txt` / `go mod download` / equivalent failed; this is distinct from CodeDepInstallFailed (which surfaces as a top-level problem) because the failure happened inside the closed stage pipeline",
		Fix:   "• read the build log via `gregale deploys status <id>` (the failing command is on the last 30 lines)\n• if a lockfile pins an incompatible version, update it\n• for private registries, confirm credentials are in `gregale secrets`",
	},
	api.CodeStageImageBuildOOM: {
		Title: "Image build ran out of memory",
		Hint:  "the build VM hit its 2 GB memory ceiling during image_build",
		Why:   "the build VM is sized at 2 vCPU + 2 GB RAM (ADR-003). A dependency tree, monorepo build, or webpack/vite compilation step exceeded that envelope; this is the most common image_build failure",
		Fix:   "• move heavy builds into a CI step that produces a pre-built artifact, then deploy via `gregale deploy --image=...`\n• for monorepos, deploy a sub-package's Dockerfile rather than the root\n• if the build genuinely needs more RAM, file a ticket — the build VM envelope is on the roadmap to be configurable per plan",
	},
	api.CodeStageImageBuildTimeout: {
		Title: "Image build timed out",
		Hint:  "the build VM exceeded the 15-minute build-time ceiling",
		Why:   "the build VM has a hard 15-minute wall-clock ceiling (ADR-791). Cold-cache dependency restores, large monorepo clones, or stuck network calls trip this; the build VM is forcibly killed",
		Fix:   "• warm the dependency cache first (`gregale deploy` will reuse a recent cache hit within 24 h)\n• split a monolithic build into smaller, parallelized CI jobs\n• if the build is genuinely large, file a ticket — the ceiling is on the roadmap to be plan-tiered",
	},
	// Recorded by the sweep that ends a build nothing is running any more.
	// The sweep writes many rows in one statement, so no placeholders here.
	api.CodeBuildTimeout: {
		Hint: "the build did not finish within its time limit and was stopped",
		Why:  "the build was still marked as running after its time limit; either a build step took too long, or the build machine stopped before it could report a result",
		Fix:  "• deploy again; the release that is serving was not changed\n• if it happens again, read the build log for the step that takes long (large dependency installs, a network call that hangs)\n• if the log just stops, contact support with the deployment id",
	},
	api.CodeBuildFailed: {
		Title: "Build failed",
		Hint:  "a step of your build exited with an error",
		Why:   "the build VM ran your app's install and build steps and one of them exited non-zero; the failing command and its output are in the build log",
		Fix:   "• read the build log: `gregale logs <slug> --deployment <id>` (`gregale deploy` prints the failing lines)\n• reproduce the step locally, fix it, and deploy again",
	},
	// No app at the source root: detection found nothing to build, so no
	// install or build step ran. observed is the configured source root;
	// nil (the root of the deployed source) keeps the static copy. A
	// GitHub-connected app's folder comes from the repository scan of a
	// project deploy; the deployment policy's root_dir only sets a project's
	// root app, and an app outside a project has no folder setting.
	api.CodeBuildUndetected: {
		Title: "No app found",
		Hint:  "Gregale found no app to build in the source root, so no build step ran",
		Why:   "Gregale picks how to build from a " + appMarkerFiles + " at the root of the deployed source (for a GitHub deploy, the repository root) and found none there; an app in a subfolder is found only by deploying the repository as a project",
		Fix:   "• if the app is in a subfolder, deploy the repository as a project, which finds the app's folder and builds from it on every push: " + projectDeployCommands + "\n• to upload only that folder once: `gregale deploy --path <DIR>`\n• or add a Dockerfile at the root of the deployed source and deploy again",
		Observed: func(observed any) (why, fix string) {
			root, _ := observed.(string)
			if root == "" {
				return "", ""
			}
			return buildUndetectedRootCopy(quotedSourceRoot(root))
		},
	},
	api.CodeBuildInfrastructure: {
		Title: "Build could not run",
		Hint:  "a platform problem stopped the build; your code did not cause it",
		Why:   "the build failed in Gregale's build infrastructure (builder VM, build disk, or control plane), or a toolchain or package registry download the build tooling needs failed upstream, before your build steps could finish",
		Fix:   "• deploy again; the build is retried from the start\n• if it keeps failing, contact support with the deployment id",
	},
	api.CodeReleaseInfrastructure: {
		Title: "Release command could not run",
		Hint:  "a platform problem stopped the release task; your release command did not cause it",
		Why:   "Gregale could not prepare the release task's environment in time, lost the task's result channel, or got an invalid answer from the task VM, so the release command did not run to a result; the previous deployment is still live",
		Fix:   "• deploy again; the release task runs from the start\n• if the release command changes data, read `gregale release summary <deployment-id>` first: when the result channel broke, the command may have run\n• if it keeps failing, contact support with the deployment id",
		// observed is the release task's failure code. After a worker lease
		// expired the command may have finished, and the next release
		// command waits until a person records a check (ADR-1448).
		Observed: func(observed any) (why, fix string) {
			if code, _ := observed.(string); code != ReleaseTaskLeaseExpired {
				return "", ""
			}
			return "Gregale lost track of the release task after your release command started, so whether it finished, and what it changed, is unknown; the previous deployment is still live",
				"• check what the release command changed (for a migration, the database's migration table)\n• record the check with `gregale release resolve <deployment-id> --app <slug> --note TEXT`; until then no later release command runs\n• then deploy again; if it happens again, contact support with the deployment id"
		},
	},
	api.CodeAppLayerTooBig: {
		Title: "App too large",
		Hint:  "the built app is larger than your plan's app filesystem",
		Why:   "your dependencies and code go into the app's own layer, apart from the shared runtime base, and each plan caps that layer; the error names the cap and the size this build needed",
		Fix:   "• install production dependencies only, and keep build caches, test data and other large files out of the deployed source\n• or move to a plan with a larger app filesystem",
		Observed: func(observed any) (why, fix string) {
			b, ok := observed.(api.AppLayerBreakdown)
			if !ok || len(b.Parts) == 0 {
				return "", ""
			}
			return appLayerWhy(b), appLayerFix(b)
		},
	},
	api.CodeStageSecurityScanFindings: {
		Title: "Security scan flagged findings",
		Hint:  "grype found CVEs at or above the plan's severity threshold",
		Why:   "the security_scan stage runs grype against the built image and refuses to advance to snapshot_prepare when the CVE severity threshold is breached (CRITICAL/HIGH on Pro+, MEDIUM on Scale). The plan's threshold is documented in pkg/api/limits.go",
		Fix:   "• run `gregale deploys status <id>` and read the CVE list in the build log\n• update the affected base image or dependency to a patched version\n• if a finding is a known-acceptable risk, file an exception via support (the per-account CVE allowlist is on the roadmap)",
	},
	api.CodeStageSnapshotPrepareTimeout: {
		Title: "Snapshot prepare timed out",
		Hint:  "the snapshot_prepare stage exceeded the scheduler's wall-clock ceiling",
		Why:   "snapshot_prepare boots the generated guest, waits for its handler, and captures the first snapshot; the scheduler deadline elapsed before vmmd completed that sequence",
		Fix:   "• check `gregale logs <slug>` for how far startup got\n• if your app needs longer to start, raise `startup_deadline_s` in gregale.yaml (or `--startup-deadline-s` on deploy)\n• otherwise retry once in case the node was saturated; include the deployment id in a support report if it repeats",
		Observed: func(observed any) (why, fix string) {
			capture, ok := observed.(SnapshotCaptureTimeout)
			if !ok {
				return "", ""
			}
			return fmt.Sprintf("your app started and passed its health check; saving its first snapshot (its memory and app layer) then took longer than the %s capture budget. This is a platform limit, not your app's startup time", capture.Budget),
				"• retry the deployment once; include the deployment id in a support report if it repeats\n• a smaller image shortens the capture\n• raising `startup_deadline_s` does not help here: the app had already started"
		},
	},
	api.CodeBeforeCheckpointFailed: {
		Title: "Before checkpoint callback failed",
		Hint:  "your before_checkpoint callback did not complete successfully",
		Why:   "the guest rejected the callback before the init snapshot was captured; its application log contains the HTTP or timeout cause",
		Fix:   "• inspect `gregale logs <slug>` for the before_checkpoint failure\n• make the configured callback return 2xx within timeout_ms, then retry the deployment",
	},
	api.CodeStageReadinessFailed: {
		Title: "Readiness probe failed",
		Hint:  "the deployed VM's /healthz never returned 200",
		Why:   "the readiness stage boots the VM and polls /healthz on the plan's readiness timeout (default 35s). The VM reached the snapshot boot but the application inside did not become ready in time — distinct from CodeAppStartupTimeout which is the wake-side counterpart",
		Fix:   "• check `gregale logs <slug>` for the boot sequence inside the guest\n• defer heavy init work until after /healthz starts listening\n• if your app genuinely needs more time, raise `startup_deadline_s` in gregale.yaml (or `--startup-deadline-s` on deploy)",
	},
	// Deploy failure codes that reached customers with no why/fix (deploy-path
	// probe 2026-11-21, R4-3: 15, 5, 3 and 6 prod failures in 30 days).
	api.CodeDeploymentVerificationUnavailable: {
		Hint: "Gregale could not start your new release to check it; your current release keeps serving",
		Why:  "the platform check that boots the new release once before it takes traffic could not finish, usually because the app's instances were all busy or a node was being replaced, sometimes because a platform service it needs (such as the one that opens an MCP probe secret) was unavailable; the error message names the cause when it is known; nothing in your code was tested",
		Fix:  "• deploy again; the previous release is still serving\n• if it repeats, check `gregale app health <slug> --explain` for instances held at the app's concurrency limit\n• include the deployment id in a support report if a third attempt fails",
	},
	api.CodeReleaseCommandFailed: {
		Hint: "your release command exited non-zero or timed out; the previous release keeps serving",
		Why:  "the deployment's release_command (often a database migration) ran before the new release took traffic and did not succeed; its output is in the release log",
		Fix:  "• read its output: `gregale release logs <id> --app <slug>`\n• fix the command or the migration, then deploy again\n• keep migrations compatible with the previous release, which serves while the command runs",
	},
	api.CodeDeploymentSmokeFailed: {
		Hint: "your new release started but did not answer its first request correctly",
		Why:  "before taking traffic Gregale sends the new release one request on its health path; the app answered with an error or closed the connection, so the release was not promoted",
		Fix:  "• check `gregale logs <slug> --since 30m` for the error the request hit\n• make sure the health path answers 2xx without external dependencies being slow\n• set hosting.health in gregale.yaml if your app serves health elsewhere",
	},
	api.CodeDeploymentVerificationContractFailed: {
		Hint: "your new release failed a required check in gregale.verify.yaml",
		Why:  "before taking traffic Gregale ran the app's verification contract against the new release; a required check failed or could not run, so the release was not promoted and the previous one keeps serving",
		Fix:  "• run `gregale deployment <id> --json` and read hosting_receipt.smoke.verification_contract for the failing check\n• fix the app or the check, then deploy again\n• mark a check `advisory: true` to report it without blocking",
	},
	api.CodeAgentImageFailed: {
		Hint: "the image of one of your agents could not be built, so the release was not promoted",
		Why:  "this release has an agent with harness.build in gregale.yaml; Gregale builds that folder's Dockerfile before the release takes traffic and the build failed, so the previous release and its agents keep running",
		Fix:  "• read the build error in the deployment's failure message\n• build the folder locally with `docker build`, or run `gregale agent dev <name>`, which builds it too\n• fix the Dockerfile, then deploy again",
	},
	api.CodeAgentDefinitionInvalid: {
		Hint: "the settings of one of your agents cannot be used, so the release was not promoted",
		Why:  "this release has an agent written in code; Gregale read the settings of its defineAgent after the build and refused one, so the previous release and its agents keep running",
		Fix:  "• read the setting's name in the deployment's failure message\n• check the agent with `gregale agent validate`\n• add the integration, bucket or webhook endpoint it names, or fix the setting, then deploy again",
	},
	api.CodeAgentTestsFailed: {
		Hint: "a test case of one of your agents did not pass, so the release was not promoted",
		Why:  "this release changes an agent that declares tests in gregale.yaml; Gregale ran them before the release took traffic and a required case failed, so the previous release and its agents keep running",
		Fix:  "• run `gregale agent tests <deployment-id>` to see each case and its run\n• fix the prompt or the case, check it with `gregale agent test <name>`, then deploy again\n• mark a case `advisory: true` to report it without blocking",
	},
	api.CodeAgentTestsUnavailable: {
		Hint: "a test case of one of your agents could not run, so the release was not promoted",
		Why:  "this release changes an agent that declares tests in gregale.yaml; a required case could not be run after several attempts, or not in time, so it says nothing about the agent; the previous release keeps running",
		Fix:  "• run `gregale agent tests <deployment-id>` to see why the case could not run\n• check the agent's AI integration and your plan's daily run limit, then deploy again",
	},
	api.CodeMCPContractBreaking: {
		Hint: "your new release breaks the MCP tools your paying customers rely on",
		Why:  "the MCP server has a published listing, so before taking traffic Gregale compared the new release's tools with the contract the listing promised; a tool was removed or its input narrowed, so the release was not promoted and the previous one keeps serving",
		Fix:  "• run `gregale deployment <id> --json` and read hosting_receipt.smoke.mcp_contract for the breaking changes\n• keep the old tool or argument working, or make the new argument optional\n• to ship the break on purpose: `gregale mcp server deploy --allow-breaking --reason \"...\"`; customers are told through mcp.contract.changed and the listing's changelog",
	},
	api.CodeMCPProbeSecretMissing: {
		Hint: "your MCP listing's probe secret is not set for this deployment; your current release keeps serving",
		Why:  "the MCP server has a published listing that names a probe secret (--probe-secret), so before taking traffic Gregale lists the new release's tools with that secret as the bearer token; the deployment's environment does not hold it, so the tools could not be listed and the release was not promoted",
		Fix:  "• set it: `gregale env set --app <slug> <NAME>=<token>` (the name is in the error), then deploy again\n• or republish the listing with another `--probe-secret`, or without one if your server lists tools without a token",
	},
	api.CodeImageNotFound: {
		Hint: "the container image you asked for could not be pulled",
		Why:  "the registry answered that the image or tag does not exist, or it is private and Gregale had no credentials for it",
		Fix:  "• check the image name and tag (`docker pull <image>` locally)\n• for a private registry, add its credentials: `gregale registry set --app <slug> --registry <host> --user <user> --password-stdin`\n• pin a digest (`image@sha256:…`) to avoid a moved tag",
	},
	api.CodeApplicationStandardsPending: {
		Hint: "your organization's application standards are still being applied to this app",
		Why:  "the organization requires standards (such as security settings) on every app, and this app's enrollment had not finished when the deploy started",
		Fix:  "• wait a minute and deploy again\n• if it persists, check `gregale app get <slug>` for the standards status, or ask your organization admin",
	},
}

// Decorate copies the catalog row for code onto p, returning p for
// chaining. When observed is non-nil and the catalog row has an
// Observed renderer, the Why/Fix fields are templated with the
// observed value; otherwise the static Why/Fix is used verbatim.
//
// Decorate overwrites Title/Hint/Why/Fix/DocsURL with the catalog
// row's values (when non-empty). The catalog is the single source
// of truth for customer-facing prose — a constructor's Title is
// scaffolding for the catalog row, not the other way around.
func Decorate(p *api.Problem, code string, observed any) *api.Problem {
	if p == nil {
		return nil
	}
	row, ok := catalog[code]
	if !ok {
		return p
	}
	if row.Title != "" {
		p.Title = row.Title
	}
	if row.Hint != "" {
		p.Hint = row.Hint
	}
	why, fix := row.Why, row.Fix
	if observed != nil && row.Observed != nil {
		// An empty templated half keeps the static one.
		w, f := row.Observed(observed)
		if w != "" {
			why = w
		}
		if f != "" {
			fix = f
		}
	}
	if why != "" {
		p.Why = why
	}
	if fix != "" {
		p.Fix = fix
	}
	if code == api.CodeAppStartupTimeout {
		if why, fix := startupFailureGuidance(p.Detail); why != "" {
			p.Why, p.Fix = why, fix
		}
	}
	if row.DocsURL != "" {
		p.DocsURL = row.DocsURL
	}
	// Runnable commands and retryability come with the prose; a caller that
	// knows the app fills placeholders with Complete (ADR-20261123230000).
	return Complete(p, Values{})
}

// Explain returns the hint, why and fix to store with a failed deployment.
// Prose the caller already chose is kept; a caller with none gets the
// catalog's for code, so no writer can leave a coded failure unexplained.
// Placeholders v knows are filled either way.
func Explain(code, detail, hint, why, fix string, v Values) (string, string, string) {
	if hint == "" && why == "" && fix == "" {
		p := Decorate(&api.Problem{Code: code, Detail: detail}, code, nil)
		hint, why, fix = p.Hint, p.Why, p.Fix
	}
	return Fill(hint, v), Fill(why, v), Fill(fix, v)
}

// ArtifactStorageFailedDetail replaces an object store's own error text, which
// names internal keys, hosts and request IDs, wherever a customer can see it.
const ArtifactStorageFailedDetail = "artifact storage was unavailable while the release was being prepared"

// ArtifactStorageFailure explains a deployment the object store failed.
func ArtifactStorageFailure() (hint, why, fix string) {
	return "a platform problem stopped this deployment; your code did not cause it",
		"Gregale's artifact storage did not accept or return the release's files, also after retries, so the release could not be prepared",
		"• deploy again; the release that is serving was not changed\n• if it keeps failing, contact support with the deployment id"
}

// IsGeneral reports whether why is the catalog's copy for code, which knows
// nothing of this failure: the error itself has to be shown beside it.
func IsGeneral(code, why string) bool {
	row, ok := catalog[code]
	return ok && row.Why != "" && why == row.Why
}

// Lookup returns the catalog row for code (used by tests + the
// cmd/gregale lint tripwire). Returns (Render{}, false) when the
// code has no row.
func Lookup(code string) (Render, bool) {
	r, ok := catalog[code]
	return r, ok
}

// Codes returns the sorted list of codes that have a catalog row.
// Used by TestEveryCodeHasWhycopyEntry to assert 1:1 membership
// with pkg/api/errors.go Code… constants.
func Codes() []string {
	out := make([]string, 0, len(catalog))
	for code := range catalog {
		out = append(out, code)
	}
	return out
}

// rawTCPServerFix is the way out for a server that speaks its own TCP
// protocol: a directly deployed image is ready once its port accepts
// connections, with no HTTP probe (ADR-20261112223000 §2).
const rawTCPServerFix = "• Gregale does not run datastores (Redis, PostgreSQL, MySQL, MongoDB): an app parks to a snapshot and keeps no data. Use managed PostgreSQL (`gregale add postgres --app <slug>`, Hobby plan and up, which sets DATABASE_URL) or a hosted service, and read its URL from the environment (`gregale env set --app <slug> REDIS_URL=<url>`)\n• another raw TCP server (a message broker, memcached) never answers HTTP: deploy its published image with `gregale deploy --image <image>@sha256:<digest> --name <slug>`, which is ready once the port accepts connections, then keep it private with `gregale app <slug> --visibility internal --ports <name>=tcp:<port>:internal`"

// startupFailureGuidance uses only known phase markers emitted by fcvm/schedd.
// Raw error text can contain guest output; never interpolate it into guidance.
// startupWindowCopy states how long an app may take to start: the spec
// cold-boot window by default, and the plan windows startup_deadline_s may
// raise it to (ADR-20261114120000).
func startupWindowCopy(verb, tail string) string {
	pro, scale := api.MustLimitsFor(api.PlanPro).MaxStartupDeadlineS, api.MustLimitsFor(api.PlanScale).MaxStartupDeadlineS
	text := fmt.Sprintf("the app must %s within its startup deadline, %d s by default; `startup_deadline_s` can raise it to %d s on Pro and %d s on Scale, not above", verb, api.ColdBootReadyWindowS, pro, scale)
	if tail != "" {
		text += ", and " + tail
	}
	return text
}

func startupFailureGuidance(detail string) (why, fix string) {
	for _, field := range strings.Fields(detail) {
		switch strings.TrimRight(field, ":;,") {
		case "startup_phase=guest_startup":
			return "The guest did not answer the readiness probe before the startup deadline. This does not establish that an HTTP health endpoint returned an unhealthy response.", fmt.Sprintf("• check `gregale logs <slug>` for process launch, image user, permissions and initialization failures\n• verify the expected listener and bind address\n• listen first and defer expensive initialization: %s\n%s", startupWindowCopy("answer", ""), rawTCPServerFix)
		case "startup_phase=handler_healthcheck":
			if strings.Contains(detail, "answered without HTTP") {
				return "The app accepted the readiness probe on its serving port and answered with something other than HTTP, as a raw TCP server (a datastore or a message broker) does. A source build must answer HTTP on that port.", rawTCPServerFix
			}
			return "The application answered readiness probes but did not report ready before the startup deadline. HTTP readiness requires a 2xx response; gRPC readiness requires SERVING.", fmt.Sprintf("• verify the configured readiness path or gRPC service and allow unauthenticated probes\n• check startup logs and required dependencies\n• report ready sooner: %s", startupWindowCopy("be ready", ""))
		case "startup_phase=image_healthcheck":
			return "The image's command healthcheck did not produce a fresh successful result for this boot or restore. A listening port alone cannot pass this check.", fmt.Sprintf("• run the declared HEALTHCHECK inside the image with its configured user, working directory and environment\n• verify the check executable and required dependencies exist\n• review command timeouts, retries and startup grace: %s", startupWindowCopy("pass its check", ""))

		}
	}
	return "", ""
}

// OOMSuggestedRAMMB is the memory to suggest after an out-of-memory kill at
// peakMB on a planMB limit: double the limit, and never less than the peak
// plus the 8 MB in-VM overhead, rounded up to 128 MB. Doubling leaves room
// for runtimes such as the JVM whose peak exceeds steady use; the kill only
// shows the limit was too small, not by how much. Zero when neither is known.
func OOMSuggestedRAMMB(peakMB, planMB int) int {
	want := max(planMB*2, peakMB+8)
	if want <= 8 {
		return 0
	}
	return (want + 127) / 128 * 128
}

// appLayerWhy names what fills an app layer over its plan's cap
// (ADR-20261130120000): the size it needs and its largest parts.
func appLayerWhy(b api.AppLayerBreakdown) string {
	names := make([]string, 0, len(b.Parts))
	for _, part := range b.Parts {
		names = append(names, fmt.Sprintf("%s %s", shortPartName(part.Name), layerPartSize(part.Bytes)))
	}
	// A whole image counts its base too; say so, or the customer looks for
	// dependencies in a source that has none (prod 2026-12-04: a 5 KB app
	// on node:lts-alpine refused at 297 MB).
	base := ""
	if b.FullRootfs {
		base = "the whole image counts, its base image included; "
	}
	if b.Ceiling {
		return base + fmt.Sprintf("this image's files take %d MB and the %s plan allows %d MB of files in a full-rootfs image; the largest parts are %s",
			b.RequiredMB, b.Plan, b.CapMB, strings.Join(names, ", "))
	}
	return base + fmt.Sprintf("this build needs %d MB and the %s plan's app filesystem holds %d MB; the largest parts are %s",
		b.RequiredMB, b.Plan, b.CapMB, strings.Join(names, ", "))
}

// appMarkerFiles are the files framework detection selects a build from
// (pkg/markers; builderd's detect error lists the same).
const appMarkerFiles = "package.json, requirements.txt, pyproject.toml, Pipfile, setup.py, go.mod or Dockerfile"

// projectDeployCommands plan a repository as a project, which gives each app
// it finds its own folder (docs/compose-deploy.md).
const projectDeployCommands = "`gregale deploy --project` in a checkout, or `gregale deploy --repo <OWNER/NAME> --ref <BRANCH> --project`"

// buildUndetectedRootCopy is build_undetected's why and fix for an app whose
// configured source root holds no app. root is already quoted.
func buildUndetectedRootCopy(root string) (why, fix string) {
	return fmt.Sprintf("Gregale picks how to build from a %s in the app's source root, %s, and found none there; the app may have moved, or the source root may name the wrong folder", appMarkerFiles, root),
		fmt.Sprintf("• deploy the repository as a project again so each app gets the folder it is in now: %s\n• for a project's root app, `gregale github setup <slug> --root-dir <DIR>` sets its folder\n• or add a Dockerfile in %s and deploy again", projectDeployCommands, root)
}

// quotedSourceRoot is a customer's source root for copy: cut to 60 bytes and
// double-quoted, never in backticks, which mark runnable commands (Commands).
func quotedSourceRoot(root string) string {
	return strconv.Quote(strings.ReplaceAll(shortPartName(root), "`", "'"))
}

// shortPartName keeps a part's name valid UTF-8 and at most 60 bytes, with
// its end (the most specific part of a path) kept and cut on a character
// boundary. The copy goes to a Postgres text column and the CLI's 512 bytes.
func shortPartName(name string) string {
	name = strings.ToValidUTF8(name, "?")
	if len(name) <= 60 {
		return name
	}
	cut := len(name) - 57
	for cut < len(name) && !utf8.RuneStart(name[cut]) {
		cut++
	}
	return "…" + name[cut:]
}

// appLayerFix leads with the smallest plan that holds the layer.
func appLayerFix(b api.AppLayerBreakdown) string {
	trim := "• remove or replace the largest dependencies, leave build-only tools (CLIs, bundlers, test tools) out of the runtime install, and keep build caches and test data out of the image"
	if b.FullRootfs {
		trim = "• for Node, Python or Go source, deploy without the Dockerfile: it builds on Gregale's shared runtime, where only your own files count\n" +
			"• or use a smaller base image and leave package managers, build tools and caches out of the final image"
	}
	switch b.FitsPlan {
	case "":
		return trim + "\n• no plan's app filesystem holds this build, so it has to get smaller"
	case b.Plan:
		return trim
	}
	return trim + fmt.Sprintf("\n• or move to the %s plan, which holds it: `gregale billing plan %s`", b.FitsPlan, b.FitsPlan)
}

// layerPartSize prints bytes as whole MB, or KB under 1 MB.
func layerPartSize(bytes int64) string {
	if bytes < 1<<20 {
		return fmt.Sprintf("%d KB", (bytes+1023)>>10)
	}
	return fmt.Sprintf("%d MB", (bytes+(1<<19))>>20)
}

// PortMismatch is an app that listens on another port than the one its
// deployment routes to.
type PortMismatch struct{ Listens, Routed string }

var portMismatchDetail = regexp.MustCompile(`the app listens on port (\d+), but this deployment routes to port (\d+)`)

// ParsePortMismatch reads the ports from vmmd's app_not_listening detail. The
// generic text says no listener was found, which is wrong here (prod hunt
// r185).
func ParsePortMismatch(detail string) (PortMismatch, bool) {
	m := portMismatchDetail.FindStringSubmatch(detail)
	if m == nil {
		return PortMismatch{}, false
	}
	return PortMismatch{Listens: m[1], Routed: m[2]}, true
}
