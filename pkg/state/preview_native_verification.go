package state

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/previewset"
)

// ReadNativePRPreviewVerification projects the automatic check from the
// selected release's hosting receipt. The release lifecycle already persists
// the receipt before publishing its terminal GitHub check update.
func ReadNativePRPreviewVerification(ctx context.Context, store interface {
	DeploymentByID(context.Context, string) (Deployment, error)
}, set PRPreviewSet, members []previewset.Member, host string) (*api.PreviewVerificationResponse, error) {
	if set.Closed || set.SetupError != "" || len(members) != 1 || set.BranchFallback != "" {
		return nil, nil
	}
	member := members[0]
	if member.AppID != set.RootAppID || member.PreviewState != PreviewPrStateOpen ||
		(member.AppStatus != string(AppActive) && member.AppStatus != string(AppEvictedCold)) ||
		set.MemberCommit(member.AppID) != set.CommitSHA ||
		!api.ValidDeploymentResponseCheckID(member.DeploymentID) ||
		(member.DeploymentStatus != string(DeployLive) && member.DeploymentStatus != string(DeployFailed)) {
		return nil, nil
	}
	dep, err := store.DeploymentByID(ctx, member.DeploymentID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if dep.ID != member.DeploymentID || dep.AppID != member.AppID || dep.CommitSHA != set.CommitSHA ||
		dep.PRNumber != set.PRNumber || string(dep.Status) != member.DeploymentStatus {
		return nil, nil
	}
	return NativePRPreviewDeploymentVerification(dep, member.Slug, host), nil
}

// ReadNativePRPreviewWorkloadVerifications reads each selected deployment
// with a pinned response check. A reused workload keeps its own source SHA.
func ReadNativePRPreviewWorkloadVerifications(ctx context.Context, store interface {
	DeploymentByID(context.Context, string) (Deployment, error)
}, set PRPreviewSet, members []previewset.Member, host string, required map[string]bool) ([]api.PreviewWorkloadVerification, error) {
	if set.Closed || set.SetupError != "" || (len(required) == 0 && (set.BranchFallback != "" || len(members) < 2)) {
		return nil, nil
	}
	var checks []api.PreviewWorkloadVerification
	for _, member := range members {
		if !required[member.AppID] && (member.ResponseContractSHA == "" || !api.ValidDeploymentResponseCheckID(member.DeploymentID)) {
			continue
		}
		check, err := nativePRPreviewWorkloadVerification(ctx, store, set, member, host)
		if err != nil {
			return nil, err
		}
		checks = append(checks, check)
	}
	return checks, nil
}

// GitHubNativePreviewRequirements finds each selected workload whose binding
// requires a native receipt. All members of a preview set share its account.
func GitHubNativePreviewRequirements(ctx context.Context, store interface {
	AppBySlug(context.Context, string) (App, error)
	AppByID(context.Context, string) (App, error)
	GetGithubInstallBindingForApp(context.Context, string, string) (GitHubBinding, error)
}, set PRPreviewSet, members []previewset.Member) (map[string]bool, error) {
	root, err := store.AppByID(ctx, set.RootAppID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	required := make(map[string]bool)
	for _, member := range members {
		if member.PreviewOfSlug == "" {
			continue
		}
		parent, err := store.AppBySlug(ctx, member.PreviewOfSlug)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		binding, err := store.GetGithubInstallBindingForApp(ctx, parent.ID, root.AccountID)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if binding.InstallID == set.InstallationID && strings.EqualFold(binding.RepoFullName, set.RepoFullName) && binding.NativePreviewRequired {
			required[member.AppID] = true
		}
	}
	return required, nil
}

// ApplyPRPreviewWorkloadVerifications keeps readiness fail-closed when a
// serving workload has no valid receipt for its required response check.
func ApplyPRPreviewWorkloadVerifications(result previewset.Result, pr int, checks []api.PreviewWorkloadVerification) previewset.Result {
	if result.Phase != previewset.PhaseLive {
		return result
	}
	switch api.PreviewWorkloadVerificationStatus(checks) {
	case api.PreviewVerificationFailed, api.PreviewVerificationUnavailable:
		result.Phase = previewset.PhaseFailed
		result.Summary = fmt.Sprintf("Preview PR #%d failed to verify all required workload responses.", pr)
	case api.PreviewVerificationPending:
		result.Phase = previewset.PhaseBuilding
		result.Summary = fmt.Sprintf("Preview PR #%d is waiting for required workload response checks.", pr)
	}
	return result
}

func nativePRPreviewWorkloadVerification(ctx context.Context, store interface {
	DeploymentByID(context.Context, string) (Deployment, error)
}, set PRPreviewSet, member previewset.Member, host string) (api.PreviewWorkloadVerification, error) {
	check := api.PreviewWorkloadVerification{
		Workload: member.WorkloadName, ParentApp: member.PreviewOfSlug, Preview: member.Slug,
		DeploymentID: member.DeploymentID, CommitSHA: set.MemberCommit(member.AppID), ContractSHA256: member.ResponseContractSHA,
		Status: api.PreviewVerificationUnavailable,
	}
	if member.PreviewState != PreviewPrStateOpen ||
		(member.AppStatus != string(AppActive) && member.AppStatus != string(AppEvictedCold)) {
		return check, nil
	}
	switch DeploymentStatus(member.DeploymentStatus) {
	case DeployPending, DeployBuilding, DeployImaging, DeploySnapshotting:
		check.Status = api.PreviewVerificationPending
		return check, nil
	case DeployFailed, DeployLive:
	default:
		return check, nil
	}
	if set.BranchFallback != "" || check.ContractSHA256 == "" || !api.ValidDeploymentResponseCheckID(check.DeploymentID) {
		return check, nil
	}
	dep, err := store.DeploymentByID(ctx, member.DeploymentID)
	if errors.Is(err, ErrNotFound) {
		return check, nil
	}
	if err != nil {
		return check, err
	}
	if dep.ID != check.DeploymentID || dep.AppID != member.AppID || dep.PRNumber != set.PRNumber ||
		dep.CommitSHA != check.CommitSHA || dep.PreviewResponseContractSHA() != check.ContractSHA256 ||
		dep.DeletedAt != nil || normalizedDeploymentScope(dep.Scope) != api.DefaultEnvScope ||
		string(dep.Status) != member.DeploymentStatus {
		return check, nil
	}
	check.Result = NativePRPreviewDeploymentVerification(dep, member.Slug, host)
	if check.Result != nil {
		check.Status = api.PreviewVerificationFailed
		if check.Result.Verified {
			check.Status = api.PreviewVerificationVerified
		}
	}
	return check, nil
}

// NativePRPreviewDeploymentVerification returns evidence for an exact
// deployment, including a verified release that was later superseded.
func NativePRPreviewDeploymentVerification(dep Deployment, slug, host string) *api.PreviewVerificationResponse {
	proof, _ := NativePRPreviewDeploymentObservation(dep, slug, host)
	return proof
}

// NativePRPreviewDeploymentObservation returns the projected status and its
// recorded failure correlation. The correlation is for diagnostic readers.
func NativePRPreviewDeploymentObservation(dep Deployment, slug, host string) (*api.PreviewVerificationResponse, *apihostingreceipt.PreviewResponseFailure) {
	if !api.ValidPreviewAppSlug(slug) {
		return nil, nil
	}
	check, failure := apihostingreceipt.ReadNativePreviewCheck(api.DeploymentResponse{
		ID: dep.ID, AppID: dep.AppID, Kind: string(dep.Kind), Status: string(dep.Status), PRNumber: dep.PRNumber,
		CommitSHA: dep.CommitSHA, StageState: dep.StageState, APIHostingReceipt: dep.APIHostingReceipt,
	})
	if check == nil {
		return nil, nil
	}
	proof := &api.PreviewVerificationResponse{RootSlug: slug, CommitSHA: dep.CommitSHA, DeploymentID: dep.ID,
		HTTPStatus: check.HTTPStatus, Verified: check.Verified, CheckedAt: check.CheckedAt, CheckedPath: check.Path}
	if proof.Verified {
		proof.ReviewURL = api.PreviewDeploymentReviewURL(host, slug, dep.ID)
	} else if validPreviewFailure(failure) {
		parent, _ := strings.CutPrefix(slug, fmt.Sprintf("pr-%d-", dep.PRNumber))
		if exact, err := api.PRPreviewSlug(parent, dep.PRNumber); err == nil && exact == slug {
			proof.Diagnostics = &api.PreviewVerificationDiagnostics{
				URL:    api.PreviewFailureDiagnosticsURL(host, slug, dep.ID),
				Lookup: api.PreviewRequestLookup{App: parent, WorkloadApp: parent, DeploymentID: dep.ID, RequestID: failure.RequestID},
			}
			return proof, failure
		}
	}
	return proof, nil
}

func validPreviewFailure(failure *apihostingreceipt.PreviewResponseFailure) bool {
	if failure == nil || !api.ValidDeploymentResponseCheckID(failure.ParentAppID) ||
		len(failure.TraceID) != 32 || !api.ValidDeploymentResponseCheckID(failure.TraceID) ||
		len(failure.RequestID) != 32 || !api.ValidDeploymentResponseCheckID(failure.RequestID) ||
		failure.RequestID == failure.TraceID || failure.LatencyMS < 0 || failure.LatencyMS > 600_000 {
		return false
	}
	id, err := uuid.Parse(failure.RequestID)
	return err == nil && id.Version() == 7 && id.Variant() == uuid.RFC4122
}
