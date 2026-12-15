package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/previewset"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) readReleasePreview(r *http.Request, acct state.Account, slug, id string, narrow []string, source *api.PreviewReleaseSelector, head string, evidence bool, logs api.PreviewBuildLogCursor) (*api.ReleasePreview, error) {
	if slug != "" && !api.ValidPreviewAppSlug(slug) && !api.ValidRepositoryPreviewSlug(slug) {
		return nil, nil
	}
	ctx := r.Context()
	dep, err := s.deploymentByDashboardID(ctx, id)
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if dep.Kind != state.DeploymentKindPreview || dep.Scope != api.DefaultEnvScope || dep.PRNumber < 0 ||
		dep.DeletedAt != nil || !api.ValidSourceConfigurationCommit(dep.CommitSHA) {
		return nil, nil
	}
	var repository string
	if source != nil {
		repo, exact := apihostingreceipt.PinnedPreviewRepository(api.DeploymentResponse{SourceURL: dep.SourceURL, CommitSHA: dep.CommitSHA})
		if !exact || !strings.EqualFold(repo, source.Repository) ||
			!source.MatchesDeploymentID(dep.ID) {
			return nil, nil
		}
		head, repository = source.CommitSHA, source.Repository
	} else if head != "" && head == dep.CommitSHA {
		return nil, nil
	}
	preview, err := s.store.AppByID(ctx, dep.AppID)
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if preview.PreviewPrNumber != dep.PRNumber || preview.PreviewOfSlug == "" ||
		preview.Status == state.AppDeleted || slug != "" && preview.Slug != slug {
		return nil, nil
	}
	if dep.PRNumber == 0 {
		if !api.ValidRepositoryPreviewSlug(preview.Slug) || preview.Visibility != api.AppVisibilityInternal ||
			preview.ProjectID != "" || head != "" && head != dep.CommitSHA {
			return nil, nil
		}
	} else {
		expected, _ := api.PRPreviewSlug(preview.PreviewOfSlug, dep.PRNumber)
		if expected == "" || preview.Slug != expected {
			return nil, nil
		}
	}
	parent, err := s.store.AppBySlug(ctx, preview.PreviewOfSlug)
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if parent.PreviewOfSlug != "" || parent.Status == state.AppDeleted ||
		source != nil && source.App != "" && parent.Slug != source.App ||
		parent.AccountID != preview.AccountID || parent.OrgID != preview.OrgID ||
		parent.ProjectID != preview.ProjectID || len(narrow) != 0 && !slices.Contains(narrow, parent.ID) {
		return nil, nil
	}
	actor := actorAccount(r, acct)
	if _, problem := appaccess.AuthorizeRoute(r, s.store, nil, actor, parent, "GET /v1/deployments/{id}"); problem != nil {
		return nil, nil //nolint:nilerr // Inaccessible releases have the same lookup result as missing releases.
	}
	out := &api.ReleasePreview{
		ParentApp: parent.Slug, ParentAppID: parent.ID, PreviewApp: preview.Slug, PreviewAppID: preview.ID,
		PRNumber: dep.PRNumber, DeploymentID: dep.ID, CommitSHA: dep.CommitSHA, Status: string(dep.Status),
	}
	var reused state.PRPreviewEnvironment
	if head != "" && head != dep.CommitSHA {
		selection, err := s.loadReusedPreviewHead(ctx, dep, preview.Slug, head, repository)
		if err != nil {
			return nil, err
		}
		if selection == nil {
			return nil, nil
		}
		reused, out.Verification, out.PRHeadSHA = selection.environment, selection.verification, head
	}
	if !evidence {
		return out, nil
	}
	if dep.Status == state.DeployLive {
		switch out.PRHeadSHA {
		case "":
			out.Readiness, err = s.releasePreviewReadiness(ctx, dep)
		default:
			out.Readiness, err = s.previewReadinessForEnvironment(ctx, dep, reused, head)
		}
		if err != nil {
			return nil, err
		}
	}
	if out.PRHeadSHA == "" {
		out.Verification = s.releasePreviewVerification(ctx, preview, dep)
	}
	if out.Verification != nil {
		out.FailureRequest = s.releasePreviewFailureRequest(r, actor, parent, preview, dep, out.Verification)
		out.Verification.Diagnostics = nil
	}
	_, denied := appaccess.AuthorizeRoute(r, s.store, nil, actor, preview, "GET /v1/deployments/{id}/logs")
	if dep.BuildID != "" {
		build, err := s.store.BuildByID(ctx, dep.BuildID)
		if err != nil && !errors.Is(err, state.ErrNotFound) && denied == nil &&
			logs.BuildID != "" && dep.BuildID == uuid.MustParse(logs.BuildID).String() {
			return nil, err
		}
		if err == nil && build.DeploymentID == dep.ID {
			out.BuildID, out.BuildStatus = build.ID, string(build.Status)
		}
	}
	if logs.BuildID != "" {
		out.BuildLogPage, err = s.releasePreviewBuildLogPage(ctx, out, logs, denied == nil)
		if err != nil {
			return nil, err
		}
	} else if out.BuildID != "" && denied == nil {
		out.BuildLogs = s.releasePreviewBuildLogs(ctx, dep.ID, out.BuildID)
	}
	return out, nil
}

type reusedPreviewHead struct {
	environment  state.PRPreviewEnvironment
	verification *api.PreviewVerificationResponse
}

func (s *server) loadReusedPreviewHead(ctx context.Context, dep state.Deployment, slug, head, repository string) (*reusedPreviewHead, error) {
	if !api.ValidSourceConfigurationCommit(head) || head == dep.CommitSHA {
		return nil, nil
	}
	env, err := s.readReusedPreviewEnvironment(ctx, dep, head, repository)
	if err != nil {
		return nil, err
	}
	proof := state.ReusedPRPreviewVerification(dep, slug, head)
	if current := env.Set.ResponseVerification; proof == nil && current.Matches(slug, head, dep.ID) {
		proof = &current
	}
	if env.Set.RootAppID != "" || proof != nil {
		return &reusedPreviewHead{environment: env, verification: proof}, nil
	}
	reader, ok := s.store.(state.PreviewReleaseLookupStore)
	if !ok {
		return nil, nil
	}
	recorded, err := reader.PreviewReleaseWasReused(ctx, dep.ID, head)
	if err != nil {
		return nil, err
	}
	if !recorded {
		return nil, nil
	}
	return &reusedPreviewHead{}, nil
}

func (s *server) readReusedPreviewEnvironment(ctx context.Context, dep state.Deployment, head, repository string) (state.PRPreviewEnvironment, error) {
	reader, ok := s.store.(state.PRPreviewEnvironmentReader)
	if !ok {
		return state.PRPreviewEnvironment{}, nil
	}
	env, err := state.PRPreviewWorkloadEnvironment(ctx, reader, dep.AppID)
	if errors.Is(err, state.ErrNotFound) {
		return state.PRPreviewEnvironment{}, nil
	}
	if err != nil {
		return state.PRPreviewEnvironment{}, err
	}
	member := env.Member(dep.AppID)
	if env.Set.Closed || env.Set.CommitSHA != head || env.Set.PRNumber != dep.PRNumber ||
		env.Set.MemberCommit(dep.AppID) != dep.CommitSHA || member == nil || member.DeploymentID != dep.ID ||
		repository != "" && !strings.EqualFold(repository, env.Set.RepoFullName) {
		return state.PRPreviewEnvironment{}, nil
	}
	return env, nil
}

func (s *server) releasePreviewReadiness(ctx context.Context, dep state.Deployment) (api.PreviewReleaseReadiness, error) {
	if !api.DeploymentReadinessComplete(dep.StageState) {
		return api.PreviewReadinessPending, nil
	}
	reader, ok := s.store.(state.PRPreviewEnvironmentReader)
	if !ok {
		return api.PreviewReadinessReady, nil
	}
	environment, err := state.PRPreviewWorkloadEnvironment(ctx, reader, dep.AppID)
	if errors.Is(err, state.ErrNotFound) {
		return api.PreviewReadinessReady, nil
	}
	if err != nil {
		return "", err
	}
	return s.previewReadinessForEnvironment(ctx, dep, environment, dep.CommitSHA)
}

func (s *server) previewReadinessForEnvironment(ctx context.Context, dep state.Deployment, environment state.PRPreviewEnvironment, head string) (api.PreviewReleaseReadiness, error) {
	set := environment.Set
	if set.CommitSHA != head {
		// A newer PR head can reuse this deployment but has its own readiness.
		return api.PreviewReadinessSuperseded, nil
	}
	if !api.DeploymentReadinessComplete(dep.StageState) {
		return api.PreviewReadinessPending, nil
	}
	requiredBrowser := set.BrowserSpec != "" && !set.BrowserAdvisory
	if set.BranchFallback != "" || len(environment.Members) < 2 && !requiredBrowser {
		return api.PreviewReadinessReady, nil
	}
	member := environment.Member(dep.AppID)
	if set.Closed || member == nil || member.DeploymentID != dep.ID {
		// A check on the replacement selection cannot certify this deployment.
		return api.PreviewReadinessSuperseded, nil
	}
	result, _, err := s.previewWorkloadReadiness(ctx, environment)
	if err != nil {
		return "", err
	}
	if requiredBrowser {
		browserStore, _ := s.store.(state.PreviewEnvironmentBrowserStore)
		result, _, err = state.ReadPreviewEnvironmentBrowserCheck(ctx, browserStore, set, environment.Members, result)
		if err != nil {
			return "", err
		}
	}
	switch result.Phase {
	case previewset.PhaseLive:
		return api.PreviewReadinessReady, nil
	case previewset.PhaseFailed:
		return api.PreviewReadinessFailed, nil
	default:
		return api.PreviewReadinessPending, nil
	}
}

func (s *server) releasePreviewVerification(ctx context.Context, preview state.App, dep state.Deployment) *api.PreviewVerificationResponse {
	var stage state.StageState
	var proof *api.PreviewVerificationResponse
	if json.Unmarshal(dep.StageState, &stage) == nil && stage.PreviewVerification != nil &&
		stage.PreviewVerification.Matches(preview.Slug, dep.CommitSHA, dep.ID) {
		proof = stage.PreviewVerification
	} else if reader, ok := s.store.(state.PRPreviewEnvironmentReader); ok {
		// Older records may still have their exact manual proof on the PR set.
		env, err := reader.PRPreviewEnvironmentByRoot(ctx, preview.ID)
		if err == nil && env.Set.ResponseVerification.Matches(preview.Slug, dep.CommitSHA, dep.ID) {
			proof = &env.Set.ResponseVerification
		}
	}
	if proof == nil {
		proof = state.NativePRPreviewDeploymentVerification(dep, preview.Slug, s.platformHost())
	}
	return proof
}

func (s *server) releasePreviewFailureRequest(r *http.Request, actor state.Account, parent, preview state.App, dep state.Deployment, proof *api.PreviewVerificationResponse) *api.PreviewRequestLookup {
	if proof.Verified || proof.Diagnostics == nil || !authmw.HasScope(r, api.ScopesReadSurface...) {
		return nil
	}
	lookup := proof.Diagnostics.Lookup
	diagnosticApp, owner, allowed := s.previewFailureDiagnosticsAccess(r, actor, preview, lookup)
	if !allowed || diagnosticApp.ID != parent.ID || lookup.DeploymentID != dep.ID {
		return nil
	}
	now := time.Now().UTC()
	retention := time.Duration(api.MustLimitsFor(owner.Plan).DebugTelemetryRetentionDays) * 24 * time.Hour
	event, found := s.previewVerificationEvent(parent, preview, dep, lookup, now.Add(-retention), now)
	if !found || event.Status != proof.HTTPStatus || !event.OccurredAt.Equal(proof.CheckedAt) {
		return nil
	}
	return &lookup
}

func (s *server) releasePreviewBuildLogs(ctx context.Context, deploymentID, buildID string) *api.ReleasePreviewBuildLogs {
	logs, ok := s.store.(state.ExactBuildLogStore)
	if !ok {
		return nil
	}
	const limit = 12
	page, err := logs.ReadExactBuildLogs(ctx, deploymentID, buildID, 0, limit+1)
	if err != nil || len(page) == 0 {
		return nil
	}
	out := &api.ReleasePreviewBuildLogs{Lines: make([]string, 0, min(limit, len(page))), Truncated: len(page) > limit}
	for i := min(limit, len(page)) - 1; i >= 0; i-- {
		line, truncated := cleanPreviewBuildLog(page[i].Line)
		out.Truncated = out.Truncated || truncated
		out.Lines = append(out.Lines, line)
	}
	return out
}

func (s *server) releasePreviewBuildLogPage(ctx context.Context, p *api.ReleasePreview, cursor api.PreviewBuildLogCursor, allowed bool) (*api.PreviewBuildLogPage, error) {
	out := &api.PreviewBuildLogPage{BuildID: cursor.BuildID, Status: api.PreviewBuildLogsUnavailable,
		AfterSeq: cursor.AfterSeq, NextAfterSeq: cursor.AfterSeq, Lines: []api.PreviewBuildLogLine{}}
	logs, ok := s.store.(state.ExactBuildLogAfterStore)
	if !ok || !allowed || p.BuildID != uuid.MustParse(cursor.BuildID).String() {
		return out, nil
	}
	rows, err := logs.ReadExactBuildLogsAfter(ctx, p.DeploymentID, p.BuildID, cursor.Sequence(), api.PreviewBuildLogPageSize+1)
	if errors.Is(err, state.ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	out.Status, out.More = api.PreviewBuildLogsAvailable, len(rows) > api.PreviewBuildLogPageSize
	for _, row := range rows[:min(len(rows), api.PreviewBuildLogPageSize)] {
		line, truncated := cleanPreviewBuildLog(row.Line)
		out.NextAfterSeq = strconv.FormatInt(row.Seq, 10)
		out.Lines = append(out.Lines, api.PreviewBuildLogLine{Seq: out.NextAfterSeq, Line: line, Truncated: truncated})
	}
	return out, nil
}

func cleanPreviewBuildLog(raw string) (string, bool) {
	const maxLineBytes = 1024
	line := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\t' {
			return ' '
		}
		return r
	}, safetext.Clean(raw))
	return safetext.Truncate(line, maxLineBytes), len(line) > maxLineBytes
}
