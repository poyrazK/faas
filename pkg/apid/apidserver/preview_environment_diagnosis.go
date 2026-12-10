package apidserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/previewset"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) previewWorkloadDiagnosis(response api.PreviewEnvironmentStatusResponse, checks []api.PreviewWorkloadVerification) *api.PreviewEnvironmentDiagnosis {
	status := api.PreviewWorkloadVerificationStatus(checks)
	diagnosis := &api.PreviewEnvironmentDiagnosis{CommitSHA: response.CommitSHA, Phase: response.Phase,
		VerificationStatus: status, WorkloadVerifications: checks}
	switch status {
	case api.PreviewVerificationFailed:
		diagnosis.NextAction = "Open the exact deployment logs to diagnose the failed workload response check."
		for _, check := range checks {
			if check.Status == status {
				member := previewset.Member{Slug: check.Preview, PreviewOfSlug: check.ParentApp, WorkloadName: check.Workload, DeploymentID: check.DeploymentID}
				diagnosis.Failure = s.previewDeploymentFailure(member, check.CommitSHA, "response_check")
				break
			}
		}
	case api.PreviewVerificationUnavailable:
		diagnosis.NextAction = "Open the deployment to investigate the unavailable response check."
	case api.PreviewVerificationPending:
		diagnosis.NextAction = "Wait for the required workload response checks."
	}
	return diagnosis
}

func (s *server) authorizePreviewWorkloadDiagnostics(r *http.Request, actor state.Account, diagnosis *api.PreviewEnvironmentDiagnosis) {
	for _, check := range diagnosis.WorkloadVerifications {
		if check.Result == nil || check.Result.Diagnostics == nil {
			continue
		}
		app, err := s.store.AppBySlug(r.Context(), check.Preview)
		if err == nil && authmw.HasScope(r, api.ScopesReadSurface...) {
			if _, _, allowed := s.previewFailureDiagnosticsAccess(r, actor, app, check.Result.Diagnostics.Lookup); allowed {
				continue
			}
		}
		check.Result.Diagnostics = nil
	}
}

func (s *server) previewEnvironmentDiagnosis(ctx context.Context, rootID string, response api.PreviewEnvironmentStatusResponse, environment state.PRPreviewEnvironment, result previewset.Result, verificationPath string) *api.PreviewEnvironmentDiagnosis {
	head := environment.Set.CommitSHA
	diagnosis := &api.PreviewEnvironmentDiagnosis{
		CommitSHA: head, Phase: response.Phase, VerificationStatus: "pending",
	}
	if configuration := environment.Set.Configuration.Report; configuration.CommitSHA == head && configuration.Status != api.SourceConfigurationReady && !environment.Set.Closed &&
		len(environment.Members) == 1 && environment.Members[0].AppID == rootID && environment.Members[0].DeploymentID == "" {
		diagnosis.Configuration = &configuration
		switch {
		case response.Phase == previewset.PhaseFailed:
			diagnosis.NextAction = "Repair the preview configuration and retry this exact PR head."
			diagnosis.Failure = &api.PreviewEnvironmentFailure{Stage: "configuration_preflight", CommitSHA: head,
				Workload: environment.Members[0].WorkloadName, ParentApp: environment.Members[0].PreviewOfSlug}
		case configuration.Status == api.PreviewConfigurationProvisioning:
			diagnosis.NextAction = "Wait for the isolated database to finish provisioning."
		default:
			diagnosis.NextAction = "Wait for the configuration recheck at this PR head."
		}
		return diagnosis
	}
	manual := s.recordedPreviewResponse(ctx, rootID, response, environment, verificationPath)
	manualSelected := verificationPath != "" && manual != nil
	if proof, err := state.ReadNativePRPreviewVerification(ctx, s.store, environment.Set, environment.Members, dashboardAPIHost(s.platformHost())); err != nil {
		s.log.DebugContext(ctx, "read PR preview response", "app_id", rootID, "err", err)
	} else if proof != nil && !manualSelected && (verificationPath == "" || proof.CheckedPath == verificationPath) {
		s.applyPreviewResponseDiagnosis(diagnosis, environment.Members[0], proof)
		return diagnosis
	}
	switch response.Phase {
	case "closed":
		diagnosis.VerificationStatus = "unavailable"
		diagnosis.NextAction = "Reopen the pull request to create a fresh preview."
	case previewset.PhaseFailed:
		diagnosis.Failure = s.previewEnvironmentFailure(ctx, environment, result.FailedMemberID)
		diagnosis.NextAction = "Open the GitHub preview check to see why the preview failed."
		if diagnosis.Failure.LogsURL != "" {
			diagnosis.NextAction = "Open the exact deployment logs to diagnose the failing workload."
		}
	case previewset.PhaseLive:
		diagnosis.NextAction = "Run the configured PR verification or verify this commit from the CLI."
		if manual != nil {
			s.applyPreviewResponseDiagnosis(diagnosis, *environment.Member(rootID), manual)
		}
	default:
		diagnosis.NextAction = "Wait for the preview of this pull request head."
	}
	return diagnosis
}

func (s *server) recordedPreviewResponse(ctx context.Context, rootID string, response api.PreviewEnvironmentStatusResponse,
	environment state.PRPreviewEnvironment, path string) *api.PreviewVerificationResponse {
	member := environment.Member(rootID)
	if member == nil || response.Phase != previewset.PhaseLive {
		return nil
	}
	proof := environment.Set.ResponseVerification
	if repair := s.promotionRepairPreviewResponse(ctx, rootID, response, environment, path); repair != nil {
		proof = *repair
	} else if !proof.Matches(response.RootSlug, environment.Set.CommitSHA, member.DeploymentID) ||
		(path != "" && proof.CheckedPath != path) {
		return nil
	}
	if proof.Verified {
		host := dashboardAPIHost(s.platformHost())
		proof.ReviewURL = api.PreviewDeploymentReviewURL(host, proof.RootSlug, proof.DeploymentID)
		if environment.Set.MemberCommit(rootID) != proof.CommitSHA {
			proof.ReviewURL = api.PreviewVerificationReviewURL(host, proof.RootSlug, proof.DeploymentID, proof.CommitSHA)
		}
	}
	return &proof
}

func (s *server) applyPreviewResponseDiagnosis(diagnosis *api.PreviewEnvironmentDiagnosis, member previewset.Member, proof *api.PreviewVerificationResponse) {
	diagnosis.Verification = proof
	if proof.Verified {
		diagnosis.VerificationStatus, diagnosis.NextAction = api.PreviewVerificationVerified, ""
		return
	}
	diagnosis.VerificationStatus = api.PreviewVerificationFailed
	diagnosis.Failure = s.previewDeploymentFailure(member, proof.CommitSHA, "response_check")
	diagnosis.NextAction = "Open the exact deployment logs to diagnose the failed application response."
}

func (s *server) promotionRepairPreviewResponse(ctx context.Context, rootID string, response api.PreviewEnvironmentStatusResponse,
	environment state.PRPreviewEnvironment, path string) *api.PreviewVerificationResponse {
	if path == "" || response.Phase != previewset.PhaseLive || len(environment.Members) != 1 {
		return nil
	}
	member := environment.Member(rootID)
	if member == nil || !api.ValidDeploymentResponseCheckID(member.DeploymentID) {
		return nil
	}
	deployment, err := s.store.DeploymentByID(ctx, member.DeploymentID)
	if err != nil || deployment.AppID != rootID {
		return nil
	}
	repair := deployment.PromotionRepairPreviewProof()
	if repair == nil || repair.App != member.PreviewOfSlug || repair.Response.CheckedPath != path ||
		!repair.Response.Matches(response.RootSlug, environment.Set.CommitSHA, member.DeploymentID) {
		return nil
	}
	return &repair.Response
}

func (s *server) previewDeploymentFailure(member previewset.Member, commit, stage string) *api.PreviewEnvironmentFailure {
	failure := &api.PreviewEnvironmentFailure{
		Stage: stage, Workload: member.WorkloadName, ParentApp: member.PreviewOfSlug,
	}
	if api.ValidDeploymentResponseCheckID(member.DeploymentID) && api.ValidPreviewAppSlug(member.Slug) {
		failure.DeploymentID = member.DeploymentID
		failure.CommitSHA = commit
		link := url.URL{
			Scheme: "https", Host: dashboardAPIHost(s.platformHost()), Path: "/dashboard/apps/" + member.Slug,
			RawQuery: url.Values{"tab": {"Deployments"}, "deployment": {member.DeploymentID}}.Encode(),
		}
		failure.LogsURL = link.String()
	}
	return failure
}

func (s *server) previewEnvironmentFailure(ctx context.Context, environment state.PRPreviewEnvironment, failedMemberID string) *api.PreviewEnvironmentFailure {
	for _, member := range environment.Members {
		if member.AppID != failedMemberID {
			continue
		}
		commit := environment.Set.MemberCommit(member.AppID)
		failure := s.previewDeploymentFailure(member, commit, "deployment")
		if failure.DeploymentID == "" {
			return failure
		}
		deployment, err := s.store.DeploymentByID(ctx, failure.DeploymentID)
		if err != nil || deployment.AppID != member.AppID || deployment.Kind != state.DeploymentKindPreview || deployment.CommitSHA != commit {
			return failure
		}
		var stages state.StageState
		if json.Unmarshal(deployment.StageState, &stages) == nil {
			for i := len(stages.History) - 1; i >= 0; i-- {
				stage := stages.History[i]
				if (stage.Status == "failed" || stage.Status == "cancelled") && state.IsStageName(stage.Name) {
					failure.Stage = string(stage.Name)
					break
				}
			}
		}
		return failure
	}
	return &api.PreviewEnvironmentFailure{Stage: "preview_setup"}
}
