package mcpmanagement

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

const continueFirstDeployTool = "gregale_continue_first_deploy"

type firstDeployArgs struct {
	PlanID string `json:"plan_id" jsonschema:"Reuse the first_deploy upload plan ID"`
	Apply  bool   `json:"apply,omitempty" jsonschema:"Apply after review or approval"`
	Path   string `json:"path,omitempty" jsonschema:"App-relative path (default /)"`
}

type firstDeployResult struct {
	RunID                string                              `json:"run_id"`
	AccountID            string                              `json:"account_id"`
	App                  string                              `json:"app"`
	Environment          string                              `json:"environment"`
	Status               string                              `json:"status"`
	ConfigurationPending string                              `json:"configuration_pending,omitempty"`
	CronActivation       *api.DeploymentCronActivationStatus `json:"cron_activation,omitempty"`
	InstallCommand       string                              `json:"install_command,omitempty"`
	Deployment           *deploymentView                     `json:"deployment,omitempty"`
	PreviewURL           string                              `json:"preview_url,omitempty"`
	Verification         *applicationResponseResult          `json:"verification,omitempty"`
	Verified             bool                                `json:"verified"`
	PublicAccessVerified bool                                `json:"public_access_verified"`
	Recovery             *Recovery                           `json:"recovery,omitempty"`
}

// Accepted first deployments can wait for build capacity for six hours, then
// build and provision before the caller can verify their response. This lease
// covers recovery of the exact receipt without extending review or approval.
const firstDeployReceiptTTL = 24 * time.Hour

func (p *releasePlan) firstDeployRecoveryActive(now time.Time) bool {
	return p.HostedFirstDeploy && now.Before(p.firstDeployRecoveryUntil)
}

func (m *management) continueFirstDeploy(ctx context.Context, args firstDeployArgs) (any, error) {
	if args.Path == "" {
		args.Path = "/"
	}
	if !api.ValidDeploymentResponseCheckPath(args.Path) {
		return nil, invalid("invalid_argument", "path must be a bounded app-relative GET path without a fragment or controls")
	}
	out, appID, receipt, err := m.firstDeployPlan(ctx, args)
	if err != nil {
		return nil, err
	}
	if out.Status == "applying" {
		return out, nil
	}
	if receipt == nil {
		if !args.Apply {
			return out, nil
		}
		if err := m.requireApplicationResponseSupport(ctx); err != nil {
			return nil, err
		}
		// Existing apply owns expiry, consent, approval, and native idempotency.
		receipt, err = m.applyLocalDeploy(ctx, applyArgs{PlanID: args.PlanID})
		if err != nil {
			return nil, err
		}
		out, appID, _, err = m.firstDeployPlan(ctx, args)
		if err != nil {
			return nil, err
		}
	}
	var accepted struct {
		PlanID     string         `json:"plan_id"`
		AccountID  string         `json:"account_id"`
		Deployment deploymentView `json:"deployment"`
	}
	data, err := json.Marshal(receipt)
	if err != nil || json.Unmarshal(data, &accepted) != nil || accepted.PlanID != args.PlanID || accepted.AccountID != out.AccountID ||
		appID == "" || accepted.Deployment.AppID != appID || !api.ValidDeploymentResponseCheckID(accepted.Deployment.ID) {
		return nil, invalid("invalid_response", "the accepted receipt did not identify this plan and its exact deployment")
	}
	d, err := m.client.GetDeployment(ctx, accepted.Deployment.ID)
	if err != nil {
		return nil, err
	}
	if d.ID != accepted.Deployment.ID || d.AppID != appID || normalizedScope(d.Scope) != out.Environment {
		return nil, invalid("invalid_response", "deployment did not identify the plan's app and environment")
	}
	deployment := projectDeployment(d)
	out.Deployment = &deployment
	if !deploymentTerminal(d) || d.Status == "live" && !api.DeploymentReadinessComplete(d.StageState) {
		out.Status = "pending"
		next := m.recoveryTool(Recovery{Action: "retry_read"}, continueFirstDeployTool, map[string]any{"plan_id": args.PlanID, "apply": false})
		// If the caller chose a path, the original arguments retain it.
		next.ReuseInputs = args.Path != "/"
		out.Recovery = &next
		return out, nil
	}
	if d.Status != "live" {
		out.Status = "deployment_failed"
		next := m.recoveryTool(Recovery{Action: "inspect"}, "gregale_get_deployment", map[string]any{"app": out.App, "deployment_id": d.ID})
		out.Recovery = &next
		return out, nil
	}

	if cron := d.Configuration.IncompleteCronActivation(); cron != nil {
		out.CronActivation = cron
		if cron.Status == "pending" {
			out.Status, out.ConfigurationPending = "configuration_pending", "crons"
			next := m.recoveryTool(Recovery{Action: "retry_read", ReuseInputs: args.Path != "/"},
				continueFirstDeployTool, map[string]any{"plan_id": args.PlanID, "apply": false})
			out.Recovery = &next
		} else {
			out.Status = "configuration_failed"
			next := m.recoveryTool(Recovery{Action: "inspect"}, "gregale_get_deployment", map[string]any{"app": out.App, "deployment_id": d.ID})
			out.Recovery = &next
		}
		return out, nil
	}

	if pending, err := m.continueFirstDeploySettings(ctx, args, &out, d); err != nil {
		return nil, err
	} else if pending {
		return out, nil
	}

	if configuration := d.Configuration; configuration != nil &&
		(configuration.PostgresChanges == api.DeploymentPostgresChangesPending ||
			configuration.PostgresChanges == api.DeploymentPostgresChangesPendingInstall) {
		out.Status, out.ConfigurationPending = "configuration_pending", "postgres_changes"
		if configuration.PostgresChanges == api.DeploymentPostgresChangesPendingInstall {
			status, err := m.client.GetPostgresChanges(ctx, out.App)
			if err != nil {
				return nil, err
			}
			if pending := status.PendingInstall; pending != nil && api.ValidDeploymentResponseCheckID(pending.CaptureID) {
				selectedID, _ := uuid.Parse(d.ID)
				installDeploymentID, err := uuid.Parse(pending.DeploymentID)
				if err == nil && installDeploymentID == selectedID {
					out.InstallCommand = "gregale postgres-changes install --app " + safetext.ShellSingleQuote(out.App) +
						" --deployment-id " + safetext.ShellSingleQuote(d.ID) + " --capture-id " + safetext.ShellSingleQuote(pending.CaptureID)
				}
			}
		}
		next := m.recoveryTool(Recovery{Action: "retry_read"}, continueFirstDeployTool, map[string]any{"plan_id": args.PlanID, "apply": false})
		next.ReuseInputs = args.Path != "/"
		out.Recovery = &next
		return out, nil
	}

	if preview, err := m.client.GetDeploymentURL(ctx, d.ID); err == nil && preview.Alive && preview.DeploymentID == d.ID && preview.AppID == d.AppID {
		out.PreviewURL = preview.URL
	}
	checked, err := m.verifyApplicationResponse(ctx, applicationResponseArgs{App: out.App, DeploymentID: d.ID, Path: args.Path})
	if err != nil {
		return nil, err
	}
	guard := checked.(*guardedRead)
	result := guard.value.(applicationResponseResult)
	out.Status, out.Verified, out.Verification = "verified", result.Verified, &result
	out.Recovery = nil
	if !result.Verified {
		out.Status = "response_failed"
		next := m.recoveryTool(Recovery{Action: "inspect"}, "gregale_get_logs", map[string]any{"app": out.App, "deployment_id": d.ID})
		out.Recovery = &next
	}
	return &guardedRead{value: out, check: guard.check}, nil
}

func (m *management) continueFirstDeploySettings(ctx context.Context, args firstDeployArgs, out *firstDeployResult, d api.DeploymentResponse) (bool, error) {
	m.mu.Lock()
	p := m.plans[args.PlanID]
	if p == nil {
		m.mu.Unlock()
		return false, invalid("invalid_plan", "the accepted first deploy is no longer retained")
	}
	if !p.firstDeploySettingsPending {
		m.mu.Unlock()
		return false, nil
	}
	if !args.Apply || p.localInFlight {
		out.Status, out.ConfigurationPending = "configuration_pending", "manifest_settings"
		next := m.recoveryTool(Recovery{Action: "retry_same_plan", ReuseInputs: args.Path != "/"},
			continueFirstDeployTool, map[string]any{"plan_id": args.PlanID, "apply": true})
		if p.localInFlight {
			next = m.recoveryTool(Recovery{Action: "retry_read", ReuseInputs: args.Path != "/"},
				continueFirstDeployTool, map[string]any{"plan_id": args.PlanID, "apply": false})
		}
		out.Recovery = &next
		m.mu.Unlock()
		return true, nil
	}
	p.localInFlight = true
	source := p.LocalSource
	m.mu.Unlock()

	err := m.resumeFirstDeploySettings(ctx, args.PlanID, out.App, d, source)

	m.mu.Lock()
	defer m.mu.Unlock()
	p.localInFlight = false
	if err != nil {
		return false, err
	}
	p.firstDeploySettingsPending = false
	if err := m.persistPlans(); err != nil {
		p.firstDeploySettingsPending = true
		return false, err
	}
	return false, nil
}

func (m *management) resumeFirstDeploySettings(ctx context.Context, planID, app string, d api.DeploymentResponse, source *localSourcePlan) error {
	uploads := m.opts.uploads
	if uploads == nil || m.opts.LocalCLI == nil {
		return invalid("cli_unavailable", "the CLI is required to resume the saved first-deploy settings")
	}
	checkpoint := uploads.firstDeployCheckpoint(planID)
	if !privateUploadDirectory(checkpoint) {
		// Older bridges saved the CLI state alongside the staged source.
		if source == nil || !source.Uploaded {
			return invalid("configuration_pending", "the first-deploy settings checkpoint is unavailable")
		}
		unpin, err := uploads.pinDir(source.Path)
		if err != nil {
			return err
		}
		defer unpin()
		checkpoint = uploadPlanCLIStateDir(source.Path)
		if !privateUploadDirectory(checkpoint) {
			return invalid("configuration_pending", "the first-deploy settings checkpoint is unavailable")
		}
	}
	ctx = context.WithValue(ctx, hostedCLIStateKey{}, checkpoint)
	attemptID := api.HostedFirstDeployAttemptID(localDeployIdempotencyKey(planID))
	data, err := m.runCLI(ctx, []string{"release", "resume", d.ID, "--app", app, "--first-deploy-attempt", attemptID}, nil)
	if err != nil {
		return err
	}
	var receipt api.DeploymentSubmissionReceipt
	if json.Unmarshal(data, &receipt) != nil || receipt.AttemptID != attemptID ||
		receipt.AppID != d.AppID || !promotionServingMatches(receipt.DeploymentID, d.ID) || receipt.AcceptedAt.IsZero() {
		return invalid("invalid_response", "settings recovery did not confirm the exact first deployment")
	}
	return nil
}

func (m *management) firstDeployPlan(ctx context.Context, args firstDeployArgs) (firstDeployResult, string, any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.plans[args.PlanID]
	if p == nil || !p.HostedFirstDeploy || p.Action != "local_deploy" {
		return firstDeployResult{}, "", nil, invalid("invalid_plan", "use this connection's uploaded first-release plan")
	}
	if err := m.defaultAccess(true); err != nil {
		return firstDeployResult{}, "", nil, err
	}
	if err := m.authorizeToolArgs(ctx, appArgs{App: p.App}, true); err != nil {
		return firstDeployResult{}, "", nil, err
	}
	out := firstDeployResult{RunID: p.ID, AccountID: p.AccountID, App: p.App, Environment: api.DefaultEnvScope, Status: "review_required"}
	if p.localInFlight {
		out.Status = "applying"
		next := m.recoveryTool(Recovery{Action: "retry_read", ReuseInputs: args.Path != "" && args.Path != "/"}, continueFirstDeployTool, map[string]any{"plan_id": p.ID, "apply": false})
		out.Recovery = &next
		return out, "", nil, nil
	}
	if p.localReceipt == nil && p.firstDeployRecoveryActive(time.Now()) {
		receipt, err := m.recoverFirstDeployReceipt(ctx, p)
		if err != nil {
			return firstDeployResult{}, "", nil, err
		}
		if receipt != nil {
			return out, p.AppID, receipt, nil
		}
	}
	if p.localReceipt == nil {
		if _, err := m.checkedLocalDeploy(ctx, args.PlanID); err != nil {
			return firstDeployResult{}, "", nil, err
		}
		next := m.recoveryTool(Recovery{Action: "retry_same_plan", ReuseInputs: args.Path != "" && args.Path != "/"}, continueFirstDeployTool, map[string]any{"plan_id": p.ID, "apply": true})
		out.Recovery = &next
	} else if time.Now().After(p.ExpiresAt) {
		return firstDeployResult{}, "", nil, invalid("plan_expired", "first deploy run expired; inspect the accepted release directly")
	}
	return out, p.AppID, p.localReceipt, nil
}

func localDeployIdempotencyKey(planID string) string {
	return "mcp-local-" + planID
}

// The native receipt lookup cannot submit or extend approval. Only an accepted
// deployment from this exact plan may be observed after the review expires.
func (m *management) recoverFirstDeployReceipt(ctx context.Context, p *releasePlan) (any, error) {
	account, err := m.client.Whoami(ctx)
	if err != nil {
		return nil, err
	}
	if account.ID != p.AccountID {
		return nil, invalid("account_changed", "account identity changed; create a new connection and plan")
	}
	attemptID := api.HostedFirstDeployAttemptID(localDeployIdempotencyKey(p.ID))
	native, err := m.client.GetDeploymentSubmission(ctx, p.App, attemptID)
	if notFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if native.AttemptID != attemptID || !api.ValidDeploymentResponseCheckID(native.AppID) || !api.ValidDeploymentResponseCheckID(native.DeploymentID) ||
		native.AcceptedAt.IsZero() || p.AppID != "" && native.AppID != p.AppID || !m.appIDAllowed(native.AppID) {
		return nil, invalid("invalid_response", "the submission receipt did not identify the reviewed first deployment")
	}
	if !time.Now().Before(native.AcceptedAt.Add(firstDeployReceiptTTL)) {
		return nil, nil
	}
	target := *p
	target.AppID = native.AppID
	receipt, err := m.localDeployResult(ctx, &target, localDeployReceipt{ID: native.DeploymentID})
	if err != nil {
		return nil, err
	}
	p.AppID = target.AppID
	if uploads := m.opts.uploads; uploads != nil && p.LocalSource != nil && p.LocalSource.Uploaded {
		if unpin, err := uploads.pinDir(p.LocalSource.Path); err == nil {
			defer unpin()
			legacy := uploadPlanCLIStateDir(p.LocalSource.Path)
			if privateUploadDirectory(legacy) {
				if _, err := uploads.keepFirstDeployCheckpoint(p.ID, legacy); err != nil {
					return nil, err
				}
			}
		}
	}
	// The native receipt proves submission only. A child process may have
	// stopped before applying its saved manifest settings.
	p.firstDeploySettingsPending = true
	return m.saveLocalDeployReceipt(p, receipt, native.AcceptedAt)
}
