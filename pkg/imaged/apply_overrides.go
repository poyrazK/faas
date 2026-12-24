// Package imaged applies deploy-time overrides (issue #460 / ADR-053) onto
// the OCI-derived AppManifest. PR-A persisted the six override columns on
// `deployments`; this file is the seam where imaged layers them onto the
// manifest that gets stamped into /etc/faas/app.json. PR-C is the follow-up
// that propagates port/healthcheck through the host-side wake path; for now
// applyOverrides writes them into the manifest anyway so the source of truth
// is consistent across all six fields.
//
// The helper is a pure function (no I/O, no DB, no app/dep lookups) so it
// pins via table-driven unit tests in apply_overrides_test.go without a test
// harness. The caller (handleDeployment → buildImageLayer / buildFunctionLayer)
// is responsible for transitioning the deployment row to FAILED via
// markDeployFailed on a non-nil error here, mirroring the dep.Handler path
// that called manifest.Validate() directly.
package imaged

import (
	"encoding/json"
	"fmt"
	"maps"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/functionlifetime"
	"github.com/onebox-faas/faas/pkg/oci"
	"github.com/onebox-faas/faas/pkg/state"
)

// imageEntrypointForCmdOverride prepares a registry image's argv for a
// cmd-only override. oci.ManifestFromConfig collapses ENTRYPOINT+CMD into one
// argv, so appending the override kept the image CMD: busybox (CMD ["sh"])
// with cmd ["sh","-c",…] ran `sh sh -c …` (H8-19). Like `docker run IMAGE
// CMD…`, the override replaces the image CMD and keeps its ENTRYPOINT.
func imageEntrypointForCmdOverride(manifest api.AppManifest, cfg oci.ImageConfig, dep state.Deployment) api.AppManifest {
	if len(dep.OverrideCmd) == 0 || len(dep.OverrideEntrypoint) > 0 || dep.Handler != "" {
		return manifest
	}
	manifest.Entrypoint = append([]string(nil), cfg.Entrypoint...)
	return manifest
}

// applyOverrides layers dep's six issue #460 / ADR-053 override columns onto
// the OCI-derived manifest in place, returning the mutated copy. Errors come
// only from json.Unmarshal on the jsonb columns — the row was already
// validated at apid-create time (CreateDeploymentOverrides.Validate at
// pkg/api/dto.go), so a json.Unmarshal failure here means a column was
// tampered with at the DB layer (or the migration is replaying old shapes).
// imaged treats that as a deploy failure.
//
// Precedence (highest wins, mirroring ADR-053 §Decision 1):
//
//   - entrypoint: OverrideEntrypoint replaces OCI cmd-derived entrypoint; if
//     only OverrideCmd is set, it is appended to the existing OCI entrypoint
//     (argv = entrypoint + cmd, mirrors OCI runtime contract).
//   - env:        OverrideEnv wins on key collision with OCI env; non-colliding
//     OCI keys pass through.
//   - env_secrets: ref strings carry through onto the manifest's EnvSecrets
//     side-channel; sealed VALUES never appear here.
//   - port:       OverridePort replaces DefaultAppPort (PR-C makes it runtime;
//     dormant until host plumbing lands).
//   - healthcheck: OverrideHealthcheck.Path replaces the OCI/missing Healthz
//     (same — dormant until PR-C).
func applyOverrides(manifest api.AppManifest, dep state.Deployment) (api.AppManifest, error) {
	// --- entrypoint + cmd (combined: argv = entrypoint + cmd) ---
	//
	// Three cases:
	//   1. both nil: no change (preserve OCI argv)
	//   2. only entrypoint set: entrypoint replaces; cmd is appended if also set
	//   3. only cmd set: cmd appends to existing OCI argv
	//   4. both set: entrypoint replaces; cmd appends (mirrors case 2)
	if len(dep.OverrideEntrypoint) > 0 || len(dep.OverrideCmd) > 0 {
		argv := append([]string(nil), dep.OverrideEntrypoint...)
		if len(argv) == 0 {
			argv = append(argv, manifest.Entrypoint...)
		}
		manifest.Entrypoint = append(argv, dep.OverrideCmd...)
	}

	// --- env (merge, override wins on key collision) ---
	if len(dep.OverrideEnv) > 0 {
		var overrideEnv map[string]string
		if err := json.Unmarshal(dep.OverrideEnv, &overrideEnv); err != nil {
			return api.AppManifest{}, fmt.Errorf("imaged: decode override_env: %w", err)
		}
		// Defensive copy: a caller that retries the helper on the same base
		// (imaged transient error, snapshot re-pull) must not see the merged
		// state from the first run. Mirrors manifestFromImageConfig's
		// cloneEnvMap helper — pre-PR-B code already deep-copied OCI env for
		// this reason. PR-B extends that invariant to the override merge.
		merged := make(map[string]string, len(manifest.Env)+len(overrideEnv))
		for k, v := range manifest.Env {
			merged[k] = v
		}
		for k, v := range overrideEnv {
			merged[k] = v // override wins (last write wins on collision)
		}
		manifest.Env = merged
	}

	// --- env_secrets (refs carry through; pkg/sched resolves at wake) ---
	if len(dep.OverrideEnvSecrets) > 0 {
		var overrideEnvSecrets map[string]string
		if err := json.Unmarshal(dep.OverrideEnvSecrets, &overrideEnvSecrets); err != nil {
			return api.AppManifest{}, fmt.Errorf("imaged: decode override_env_secrets: %w", err)
		}
		merged := make(map[string]string, len(manifest.EnvSecrets)+len(overrideEnvSecrets))
		for k, v := range manifest.EnvSecrets {
			merged[k] = v
		}
		for k, v := range overrideEnvSecrets {
			merged[k] = v
		}
		manifest.EnvSecrets = merged
	}

	// --- port (dormant until PR-C; written to manifest for source-of-truth) ---
	if dep.OverridePort != 0 {
		manifest.Port = dep.OverridePort
	}

	// --- healthcheck (dormant until PR-C; only Path is surfaced today) ---
	if len(dep.OverrideHealthcheck) > 0 {
		var hc api.DeploymentHealthcheck
		if err := json.Unmarshal(dep.OverrideHealthcheck, &hc); err != nil {
			return api.AppManifest{}, fmt.Errorf("imaged: decode override_healthcheck: %w", err)
		}
		if hc.Path != "" {
			manifest.Healthz = hc.Path
		}
		if hc.StartPeriodS < 0 || int64(hc.StartPeriodS) > api.OCIHealthcheckDurationMaxSeconds {
			return api.AppManifest{}, fmt.Errorf("healthcheck start_period_s cannot be represented as a runtime duration")
		}
		// M-1 (ADR-136) surfaces Test + StartPeriodS onto AppManifest.Healthcheck
		// when the override declares them, so the OCI HEALTHCHECK shape flows
		// through to the per-VM manifest alongside the Path projection above.
		// Runtime polling lands in M-2 (ADR-X5); the field stays dormant on
		// guest-init until then, but the wire shape is canonical from
		// commit 6 onward.
		if len(hc.Test) > 0 || hc.StartPeriodS > 0 {
			mh := manifest.Healthcheck
			if mh == nil {
				mh = &api.AppManifestHealthcheck{}
			} else {
				copyCheck := *mh
				mh = &copyCheck
			}
			if len(hc.Test) > 0 {
				mh.Test = append([]string(nil), hc.Test...)
			}
			if hc.StartPeriodS > 0 {
				mh.StartPeriodS = hc.StartPeriodS
				if mh.ImageTiming != nil {
					timing := *mh.ImageTiming
					timing.StartPeriodNS = int64(time.Duration(hc.StartPeriodS) * time.Second)
					mh.ImageTiming = &timing
				}
			}
			manifest.Healthcheck = mh
		}
		// IntervalS/TimeoutS/Retries belong in pkg/fcvm/vmm.go::waitReady
		// after PR-C; today's waitReady is a bare TCP accept and has no
		// field for them. The manifest schema does not carry these yet
		// (would require a v2 contract). PR-B intentionally drops them.
	}

	return manifest, nil
}

// applyAppLifecycle overlays customer-owned lifecycle settings after image and
// deployment overrides. The app row is the source of truth for these fields;
// image config must not be able to change whether a workload is request,
// service, worker, or job mode.
func applyAppLifecycle(manifest api.AppManifest, app state.App) api.AppManifest {
	// Project reconciliation stores generated GREGALE_SERVICE_*_URL and
	// GREGALE_SERVICE_*_HTTPS_URL values
	// on the app manifest. Merge them after image/deployment env so the
	// platform-owned service endpoints cannot be shadowed by an image layer.
	if len(app.Manifest.Env) > 0 {
		merged := make(map[string]string, len(manifest.Env))
		for k, v := range manifest.Env {
			merged[k] = v
		}
		for k, v := range app.Manifest.Env {
			merged[k] = v
		}
		manifest.Env = merged
	}
	// A non-nil app-owned declaration replaces image-derived listeners. An
	// explicit empty slice therefore clears public listener selectors while a
	// nil slice preserves the image contract for guest discovery.
	if app.Manifest.Ports != nil {
		manifest.Ports = make([]api.WorkloadPort, len(app.Manifest.Ports))
		copy(manifest.Ports, app.Manifest.Ports)
		if len(manifest.Ports) > 0 && manifest.Port == 0 {
			for _, port := range manifest.Ports {
				if port.EffectiveProtocol() == api.WorkloadPortTCP {
					manifest.Port = port.Port
					break
				}
			}
		}
	}
	manifest.Profiling = nil
	if app.Manifest.Profiling != nil {
		cfg := *app.Manifest.Profiling
		manifest.Profiling = &cfg
	}
	manifest.Tracing = nil
	if app.Manifest.Tracing != nil {
		cfg := *app.Manifest.Tracing
		manifest.Tracing = &cfg
	}
	manifest.IssueCapture = app.Manifest.IssueCapture
	manifest.ExecutionMode = app.Manifest.ExecutionMode
	manifest.RestartPolicy = app.Manifest.RestartPolicy
	// Compose secrets the main workload reads from /run/secrets
	// (ADR-20261023090000); like service URLs, they come from the app's
	// project-reconciled manifest.
	manifest.SecretFiles = api.CloneSecretFiles(app.Manifest.ProjectSecretFiles)
	// Compose configs rootfs writes into the app layer (ADR-20261206120000).
	manifest.ConfigFiles = api.CloneConfigFiles(app.Manifest.ProjectConfigFiles)
	// The Compose hostname and extra_hosts guest-init applies at boot
	// (ADR-20261208090000).
	manifest.Hostname = app.Manifest.ProjectHostname
	manifest.ExtraHosts = api.CloneHostEntries(app.Manifest.ProjectExtraHosts)
	// And the Compose ulimits it sets on the app process (ADR-20261208170000).
	manifest.Ulimits = api.CloneUlimits(app.Manifest.ProjectUlimits)
	// And the sysctls, capabilities, shm_size and tmpfs it applies before
	// the app starts (ADR-20261213183620).
	manifest.ContainerOptions = app.Manifest.ProjectContainerOptions.Clone()
	manifest.AfterRestore = nil
	if app.Manifest.AfterRestore != nil {
		hook := *app.Manifest.AfterRestore
		manifest.AfterRestore = &hook
	}
	manifest.BeforeCheckpoint = nil
	if app.Manifest.BeforeCheckpoint != nil {
		hook := *app.Manifest.BeforeCheckpoint
		manifest.BeforeCheckpoint = &hook
	}
	if app.Type == state.AppTypeFunction {
		functionlifetime.ConfigureResources(&manifest, app.Runtime)
	}
	manifest.StartupDeadlineS = app.Manifest.StartupDeadlineS
	manifest.MaxRetries = app.Manifest.MaxRetries
	manifest.RequestTimeoutS = app.Manifest.RequestTimeoutS
	manifest.CrawlerPolicy = app.Manifest.CrawlerPolicy
	if app.Manifest.ServiceReplicas == nil {
		manifest.ServiceReplicas = nil
	} else {
		manifest.ServiceReplicas = &api.ServiceReplicas{
			Min:     app.Manifest.ServiceReplicas.Min,
			Max:     app.Manifest.ServiceReplicas.Max,
			Desired: app.Manifest.ServiceReplicas.Desired,
		}
	}
	return manifest
}

// applyFunctionCallables gives a function's typed client the names it may
// call (ADR-20261111150000), as GREGALE_FUNCTIONS. Fixed at build time like
// function_concurrency: a changed project needs a deploy, which it gets.
func applyFunctionCallables(manifest api.AppManifest, app state.App) api.AppManifest {
	if len(app.Manifest.FunctionCallables) == 0 {
		return manifest
	}
	raw, err := json.Marshal(app.Manifest.FunctionCallables)
	if err != nil {
		return manifest
	}
	env := maps.Clone(manifest.Env)
	if env == nil {
		env = map[string]string{}
	}
	env[api.FunctionCallablesEnv] = string(raw)
	manifest.Env = env
	return manifest
}

// applyFunctionInputSchema gives a function's adapter the schema it checks
// typed-client calls against (ADR-20261111150000).
func applyFunctionInputSchema(manifest api.AppManifest, app state.App) api.AppManifest {
	if len(app.Manifest.FunctionInputSchema) == 0 {
		return manifest
	}
	env := maps.Clone(manifest.Env)
	if env == nil {
		env = map[string]string{}
	}
	env[api.FunctionInputSchemaEnv] = string(app.Manifest.FunctionInputSchema)
	manifest.Env = env
	return manifest
}

// applyFunctionWorkflow marks a workflow function's build so its adapter
// refuses requests that are not workflow calls (ADR-20261113120824
// amendment 1).
func applyFunctionWorkflow(manifest api.AppManifest, app state.App, dep state.Deployment) api.AppManifest {
	if !isWorkflowFunction(app, dep) {
		return manifest
	}
	env := maps.Clone(manifest.Env)
	if env == nil {
		env = map[string]string{}
	}
	env[api.FunctionWorkflowEnv] = "1"
	manifest.Env = env
	return manifest
}

// isWorkflowFunction reports whether dep is a workflow function's release: a
// function whose deployment declares a code workflow entered at "/", the
// function's own path (ADR-20261113120824 §1). An unreadable workflow set
// is not one; apid validated it when the deployment was created.
func isWorkflowFunction(app state.App, dep state.Deployment) bool {
	if app.Type != state.AppTypeFunction || len(dep.Workflows) == 0 {
		return false
	}
	var workflows []api.WorkflowSpec
	if err := json.Unmarshal(dep.Workflows, &workflows); err != nil {
		return false
	}
	for _, w := range workflows {
		if w.Code != nil && w.Code.Path == "/" {
			return true
		}
	}
	return false
}

// applyFunctionConcurrency tells a function's generated adapter how many
// requests one worker may serve at once (ADR-1342). The default of one
// leaves the env untouched, so existing functions build exactly as before.
// The value is fixed at build time: a changed setting needs a deploy.
func applyFunctionConcurrency(manifest api.AppManifest, app state.App) api.AppManifest {
	if app.Manifest.FunctionConcurrency <= 1 {
		return manifest
	}
	env := maps.Clone(manifest.Env)
	if env == nil {
		env = map[string]string{}
	}
	env[api.FunctionConcurrencyEnv] = strconv.Itoa(app.Manifest.FunctionConcurrency)
	manifest.Env = env
	return manifest
}
