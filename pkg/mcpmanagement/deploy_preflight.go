package mcpmanagement

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type deployCandidate struct {
	Image, Repo, Commit string
}

// The digest is an optional consistency check, never evidence of authorization.
// Exclude timestamps and runtime observations so a fresh read can match.
func (c deployCandidate) digest(hash [32]byte, review api.AppReleaseReview) string {
	review.Scope = normalizedScope(review.Scope)
	if len(review.ServingDeploymentIDs) == 0 {
		review.ServingDeploymentIDs = nil
	}
	data, _ := json.Marshal(struct {
		Candidate deployCandidate
		AppHash   [32]byte
		Release   api.AppReleaseReview
	}{c, hash, review})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func (p *releasePlan) checkPreflight(want string, c deployCandidate) error {
	if want == "" {
		return nil
	}
	if p.review == nil || (c.Image == "" && (c.Repo == "" || p.EnvironmentID != "" || !api.ValidSourceConfigurationCommit(c.Commit))) ||
		want != c.digest(p.appHash, *p.review) {
		return invalid("preflight_changed", "the candidate or release baseline changed. Repeat gregale_preflight before planning")
	}
	return nil
}

type deployEvidence struct {
	checks     map[string]preflightCheck
	review     api.AppReleaseReview
	health     api.AppHealthResponse
	operations api.AppOperationalSummary
	preview    *api.AppOperationPreview
	config     *api.SourceConfigurationPreflight
}

type deploymentFinding struct {
	Code   string `json:"code"`
	Action string `json:"action"`
}

type deploymentReadiness struct {
	Status         string              `json:"status"`
	Mode           string              `json:"execution_mode"`
	Blockers       []deploymentFinding `json:"blockers"`
	Warnings       []deploymentFinding `json:"warnings"`
	Unknowns       []deploymentFinding `json:"unknowns"`
	DeferredChecks []string            `json:"deferred_checks"`
	Review         *reviewToolInputs   `json:"review,omitempty"`
}

func (d *deploymentReadiness) block(code, action string) {
	d.Blockers = append(d.Blockers, deploymentFinding{code, action})
}

func (d *deploymentReadiness) unknown(code, action string) {
	d.Unknowns = append(d.Unknowns, deploymentFinding{code, action})
}

func (d *deploymentReadiness) warn(code, action string) {
	d.Warnings = append(d.Warnings, deploymentFinding{code, action})
}

func (m *management) assessDeploy(ctx context.Context, args appArgs, app api.AppResponse, env api.ProjectEnvironmentResponse, c deployCandidate, e deployEvidence) (*deploymentReadiness, error) {
	d := &deploymentReadiness{
		Mode:     app.Manifest.EffectiveExecutionMode(),
		Blockers: []deploymentFinding{}, Warnings: []deploymentFinding{}, Unknowns: []deploymentFinding{},
		DeferredChecks: []string{"quota", "request", "runtime_health"},
	}
	if check := e.checks["write_consent"]; check.Status == "blocked" {
		d.block(check.Reason, "Use a connection with explicit write consent for this app and environment.")
	}
	if e.checks["durable_state"].Status == "blocked" {
		d.block("store_unavailable", "Restore the plan store before creating a proposal.")
	}
	if e.checks["direct_release"].Status == "blocked" {
		d.block("protected_environment", "Use the approved environment promotion workflow for this target.")
	}
	if c.Repo != "" {
		switch {
		case e.config == nil || !e.config.Matches(args.App, app.ID, c.Commit) || e.config.Status == api.SourceConfigurationUnknown:
			d.unknown("configuration_unconfirmed", "Confirm repository access and repeat the configuration check on this exact commit.")
		case e.config.Status == api.SourceConfigurationBlocked:
			d.block("configuration_blocked", "Resolve missing or unready bindings listed in configuration_preflight and recheck this commit.")
		}
	}

	workload := d.Mode == api.ExecutionModeService || d.Mode == api.ExecutionModeWorker
	if !workload && d.Mode != api.ExecutionModeRequest {
		d.block("unsupported_release", "Use a release workflow that supports the app's execution mode.")
	}
	review := e.review
	if e.checks["release_review"].Status != "passed" ||
		(review.LatestDeploymentID != "" && validateSegment(review.LatestDeploymentID, "deployment_id") != nil) ||
		(len(review.ServingDeploymentIDs) > 0 && !validServingDeploymentIDs(review.ServingDeploymentIDs)) {
		d.unknown("release_unconfirmed", "Refresh the selected environment's release review before planning.")
	} else {
		if len(review.ServingDeploymentIDs) > 1 {
			d.block("release_split", "Review the active traffic split before planning a single-release deployment.")
		}
		if workload && review.LatestDeploymentID != "" {
			latest, err := m.incidentDeployment(ctx, app.ID, normalizedScope(args.Environment), review.LatestDeploymentID)
			if err != nil {
				d.unknown("rollout_unconfirmed", "Inspect the latest deployment in this environment before replacing a generation.")
			} else if !deploymentTerminal(latest) {
				d.block("rollout_active", "Watch the active rollout to completion before planning a new generation.")
			}
		}
	}

	// The probes run sequentially. Don't hand a replacement app or environment
	// evidence collected under the original selection.
	current, selected, err := m.appEnvironment(ctx, args.App, args.Project, args.Environment, false)
	if err != nil {
		return nil, err
	}
	if current.ID != app.ID || current.Slug != args.App || selected.ID != env.ID || selected.ProjectID != env.ProjectID || !m.appIDAllowed(current.ID) {
		return nil, invalid("app_access_denied", "the selected target changed during preflight. Reconnect and inspect the target again")
	}
	hash, err := appConfigurationHash(app)
	if err != nil {
		return nil, err
	}
	currentHash, err := appConfigurationHash(current)
	if err != nil {
		return nil, err
	}
	if hash != currentHash || selected.Protected != env.Protected {
		d.unknown("configuration_changed", "Repeat preflight against the updated app and environment settings.")
	}
	now := time.Now()
	d.checkAdmission(e, now)
	d.checkReleaseHealth(e, app.ID, env, normalizedScope(args.Environment), now)
	switch {
	case len(d.Blockers) != 0:
		d.Status = "blocked"
		return d, nil
	case len(d.Unknowns) != 0:
		d.Status = "inconclusive"
		return d, nil
	case len(d.Warnings) != 0:
		d.Status = "needs_attention"
	default:
		d.Status = "no_observed_blockers"
	}
	if c.Image == "" && c.Repo == "" {
		return d, nil
	}

	tool := "gregale_plan_deploy"
	pinned := map[string]string{"app": args.App, "preflight_digest": c.digest(hash, review)}
	if args.Environment != "" {
		pinned["project"], pinned["environment"] = args.Project, args.Environment
	}
	if c.Repo != "" {
		tool = "gregale_plan_source_deploy"
		pinned["repo"], pinned["ref"] = c.Repo, c.Commit
		if workload {
			pinned["rollout_mode"] = d.Mode
		}
	} else {
		pinned["image"] = c.Image
		if workload {
			tool = "gregale_plan_workload_rollout"
		}
	}
	inputs := m.reviewInputs(ctx, tool, pinned, "reason")
	d.Review = &inputs
	return d, nil
}

func (d *deploymentReadiness) checkAdmission(e deployEvidence, now time.Time) {
	p := e.preview
	if p == nil || now.Sub(p.CheckedAt) > time.Minute {
		d.unknown("admission_unconfirmed", "Refresh the native deployment preview for this target.")
		return
	}
	// Use fixed local actions and a stable order. Unknown quota and exact
	// request checks are expected until native admission.
	blocked, unknown := false, false
	for _, item := range []struct{ key, action string }{
		{"scope", "Confirm that the connection has deploy write scope."},
		{"role", "Confirm deployment permission for this app with its owner."},
		{"email", "Complete email verification before deploying."},
		{"account", "Resolve the account deployment restriction."},
		{"environment", "Review the target environment's deployment restrictions."},
		{"capability", "Confirm deployment availability for this account and app."},
	} {
		if p.Checks[item.key].Status == "blocked" {
			blocked = true
			if item.key != "environment" || e.checks["direct_release"].Status != "blocked" {
				d.block("native_"+item.key, item.action)
			}
		}
	}
	for key, check := range p.Checks {
		if check.Status == "unknown" && key != "quota" && key != "request" {
			unknown = true
		}
	}
	if p.Admission == "blocked" && !blocked {
		d.block("native_admission", "Resolve the restriction in authorization_preview before deployment.")
	}
	if unknown {
		d.unknown("admission_unconfirmed", "Resolve the unknown policy checks in authorization_preview and retry.")
	}
}

func (d *deploymentReadiness) checkReleaseHealth(e deployEvidence, appID string, env api.ProjectEnvironmentResponse, scope string, now time.Time) {
	h := e.health
	if e.checks["scoped_health"].Status != "passed" || h.AppID != appID || h.Scope != scope || h.ProjectID != env.ProjectID || h.EnvironmentID != env.ID || !h.Current(now) {
		d.unknown("health_unconfirmed", "Refresh gregale_get_health for this environment and repeat preflight.")
		return
	}
	if e.checks["release_review"].Status == "passed" && (h.LatestDeploymentID != e.review.LatestDeploymentID ||
		!slices.Equal(sortedDeploymentIDs(h.ServingDeploymentIDs), sortedDeploymentIDs(e.review.ServingDeploymentIDs))) {
		d.unknown("release_changed", "Health and release review disagree. Repeat preflight once the release settles.")
		return
	}
	triage := h.CurrentTriage(now).Code
	if obs := observeRecoveryRequests(h, now); triage == api.AppHealthTriageRequestErrors || obs != nil && obs.failing() {
		d.warn("request_errors", "Inspect current request failures and confirm whether this change addresses them.")
	}
	switch triage {
	case api.AppHealthTriageFailedRelease:
		d.warn("failed_release", "Inspect the latest failed deployment and verify the candidate addresses its failure.")
	case "unconfirmed", "request_evidence_stale":
		d.unknown("health_unconfirmed", "Refresh scoped health and its request evidence before planning.")
	case "healthy", "idle", api.AppHealthTriageRequestErrors:
	default:
		d.warn("health_degraded", "Inspect the failing checks in gregale_get_health before reviewing this change.")
	}
	ops, monitor := e.operations, e.operations.Monitoring
	if ops.AppID == appID && ops.ProjectID == env.ProjectID && ops.EnvironmentID == env.ID && ops.Scope == scope &&
		monitor.Available && monitor.Status == "violated" && slices.Contains(h.ServingDeploymentIDs, monitor.DeploymentID) {
		d.warn("route_budget_violated", "Review current route budget violations in gregale_get_operational_summary.")
	}
}
