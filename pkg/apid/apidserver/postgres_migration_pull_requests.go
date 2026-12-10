package apidserver

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/managedpg"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) postgresMigrationPullRequests() *managedpg.MigrationPullRequests {
	return &managedpg.MigrationPullRequests{
		Runs: s.postgresRehearsals, Apps: s.store, Rollout: s.postgresRehearsalRollout,
		Resolve: s.resolvePostgresMigrationPR, Source: s.postgresMigrationPRSource, SourceMajor: s.postgresMigrationSourceMajor,
		Start:   s.reservePostgresMigrationRehearsal,
		Publish: s.publishPostgresMigrationPR, Logger: s.log,
	}
}

func (s *server) postgresMigrationSourceMajor(ctx context.Context, accountID, appID, databaseID string) (int, error) {
	if s.managedPostgres == nil {
		return 0, managedpostgres.ErrUnavailable
	}
	ctx, err := s.rehearsalOwnership(ctx, accountID)
	if err != nil {
		return 0, err
	}
	if err := s.requirePostgresMigrationBinding(ctx, accountID, appID, databaseID); err != nil {
		return 0, err
	}
	database, err := s.managedPostgres.Get(ctx, accountID, databaseID)
	if err != nil {
		return 0, err
	}
	if database.State != managedpostgres.StateReady {
		return 0, managedpostgres.ErrNotReady
	}
	return database.Spec.PostgresMajor, nil
}

func (s *server) trackPostgresMigrationPR(ctx context.Context, account state.Account, event api.GitHubPullRequestEvent) error {
	if s.postgresRehearsals == nil || !s.postgresRehearsalRollout.Allows(account.ID) || event.PullRequest.Fork {
		return nil
	}
	store, ok := s.store.(interface {
		ListGitHubInstallBindingsForInstallation(context.Context, int64) ([]state.GitHubBinding, error)
	})
	if !ok {
		return nil
	}
	bindings, err := store.ListGitHubInstallBindingsForInstallation(ctx, event.InstallationID)
	if err != nil {
		return err
	}
	prs := s.postgresMigrationPullRequests()
	for _, binding := range bindings {
		if binding.AccountID != account.ID || binding.InstallID != event.InstallationID || !ci.ValidID(binding.BindingID) ||
			binding.RepoID <= 0 || !strings.EqualFold(binding.RepoFullName, event.Repository.FullName) {
			continue
		}
		if err := prs.Track(ctx, binding, int64(event.PullRequest.Number)); err != nil {
			return err
		}
	}
	return nil
}

func (s *server) resolvePostgresMigrationPR(ctx context.Context, binding state.GitHubBinding, number int64) (ci.PullRequestState, error) {
	provider, ok := s.githubd.(interface {
		githubdgrpc.CIPullRequestService
		GetBranchHead(context.Context, string, int64, string, string) (string, bool, error)
	})
	if !ok {
		return ci.PullRequestState{}, ci.ErrGitHubUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	pr, err := provider.GetCIPullRequest(ctx, binding.AccountID, binding.InstallID, binding.RepoFullName, number)
	if err != nil || !pr.Valid(number) {
		return ci.PullRequestState{}, ci.ErrGitHubUnavailable
	}
	if pr.State == "open" && !pr.Draft && pr.BaseBranch == binding.ProductionBranch &&
		pr.BaseRepositoryID == binding.RepoID && pr.HeadRepositoryID == binding.RepoID &&
		strings.EqualFold(pr.BaseRepository, binding.RepoFullName) {
		// Resolve the branch itself so a base-only push invalidates the pair
		// independently of the pull-request metadata's refresh.
		sha, found, err := provider.GetBranchHead(ctx, binding.AccountID, binding.InstallID, binding.RepoFullName, pr.BaseBranch)
		if err != nil || !found || !ci.ValidCommitSHA(sha) || sha == strings.Repeat("0", 40) {
			return ci.PullRequestState{}, ci.ErrGitHubUnavailable
		}
		pr.BaseSHA = sha
	}
	return pr, nil
}

func (s *server) postgresMigrationPRSource(ctx context.Context, binding state.GitHubBinding, sha, root string, base bool) (postgresrehearsal.PRSource, error) {
	stream, problem := s.streamSourceTarball(ctx, binding.AccountID, binding.InstallID, binding.RepoFullName, sha, postgresrehearsal.PRMaxArchiveBytes)
	if problem != nil {
		return postgresrehearsal.PRSource{}, ci.ErrGitHubUnavailable
	}
	source, readErr := postgresrehearsal.ReadPRSourceWithTrafficPreview(stream.Body, root, base)
	if readErr != nil {
		// The compressed stream is bounded by githubd. Drain it to collect
		// the final commit identity and distinguish a malformed archive from
		// an interrupted transfer.
		_, _ = io.Copy(io.Discard, stream.Body)
	}
	closeErr := stream.Body.Close()
	if stream.Stats != nil && stream.Stats.Truncated {
		return postgresrehearsal.PRSource{}, postgresrehearsal.ErrPRSourceInvalid
	}
	if closeErr != nil || stream.Stats == nil || stream.Stats.Err != nil || stream.Stats.ResolvedCommitSHA != sha {
		return postgresrehearsal.PRSource{}, ci.ErrGitHubUnavailable
	}
	return source, readErr
}

func (s *server) publishPostgresMigrationPR(ctx context.Context, binding state.GitHubBinding, app state.App, pr ci.PullRequestState, view api.PostgresMigrationPullRequest) error {
	provider, ok := s.githubd.(githubdgrpc.PostgresMigrationCheckService)
	if !ok {
		return ci.ErrGitHubUnavailable
	}
	req := &githubdpb.WritePostgresMigrationCheckRequest{AccountId: binding.AccountID, InstallationId: binding.InstallID,
		RepoFullName: binding.RepoFullName, RepoId: binding.RepoID, PrNumber: pr.Number, BaseBranch: pr.BaseBranch,
		BaseSha: pr.BaseSHA, HeadSha: pr.HeadSHA, BindingId: binding.BindingID, AppSlug: app.Slug, Status: view.Status, Code: view.Code}
	req.AppRootSha256 = fmt.Sprintf("%x", sha256.Sum256([]byte(app.RootDir)))
	if view.LockRisks != nil {
		req.LockRisksAnalyzed, req.LockRisksTruncated = true, view.LockRisksTruncated
		for _, risk := range *view.LockRisks {
			req.LockRisks = append(req.LockRisks, &githubdpb.PostgresMigrationLockRisk{Code: risk.Code, Path: risk.Path, Line: int32(risk.Line)})
		}
	}
	if probe := view.LockProbe; probe != nil {
		req.LockProbe = &githubdpb.PostgresMigrationLockProbe{
			Outcome: probe.Outcome, Code: probe.Code, Path: probe.Path, Line: int32(probe.Line),
			Schema: probe.Schema, Table: probe.Table, LockBudgetMs: int32(probe.LockBudgetMS),
		}
	}
	if traffic := view.Traffic; traffic != nil {
		req.Traffic = &githubdpb.PostgresMigrationTraffic{
			Outcome: traffic.Outcome, Code: traffic.Code, Path: traffic.Path, LockBudgetMs: int32(traffic.LockBudgetMS),
			Baseline: postgresMigrationCheckTrafficPhase(traffic.Baseline), During: postgresMigrationCheckTrafficPhase(traffic.During),
		}
	}
	if setup := view.TrafficSetup; setup != nil {
		req.TrafficSetup = &githubdpb.PostgresMigrationTrafficSetup{
			Status: setup.Status, Code: setup.Code, Path: setup.Path, Revision: setup.Revision,
		}
		if measurement := setup.Measurement; measurement != nil {
			req.TrafficSetup.MeasurementStatus, req.TrafficSetup.MeasurementCode = measurement.Status, measurement.Code
		}
	}
	req.TrafficBudget = postgresMigrationCheckTrafficBudget(view.TrafficBudget)
	req.TrafficCoverage = postgresMigrationCheckTrafficCoverage(view.TrafficCoverage)
	for _, workload := range view.TrafficWorkloads {
		req.TrafficWorkloads = append(req.TrafficWorkloads, &githubdpb.PostgresMigrationTrafficWorkload{
			Name: workload.Name, Status: workload.Status, Path: workload.Path,
			Budget: postgresMigrationCheckTrafficBudget(workload.Budget), Coverage: postgresMigrationCheckTrafficCoverage(workload.TrafficCoverage),
		})
	}
	if writers := view.WriterCompatibility; writers != nil {
		wire := &githubdpb.PostgresMigrationWriterCompatibility{Status: writers.Status, Code: writers.Code,
			Path: writers.Path, FixturePath: writers.FixturePath, RunId: writers.RunID}
		for _, item := range writers.Cases {
			wire.Cases = append(wire.Cases, &githubdpb.PostgresMigrationWriterCase{
				Name: item.Name, Status: item.Status, Code: item.Code, Check: item.Check,
			})
		}
		req.WriterCompatibility = wire
	}
	if view.Run != nil {
		req.RunId = view.Run.RunID
	}
	if err := provider.WritePostgresMigrationCheck(ctx, req); err != nil {
		return ci.ErrGitHubUnavailable
	}
	return nil
}

func postgresMigrationCheckTrafficCoverage(coverage *api.PostgresMigrationTrafficCoverage) *githubdpb.PostgresMigrationTrafficCoverage {
	if coverage == nil {
		return nil
	}
	wire := &githubdpb.PostgresMigrationTrafficCoverage{ProbeLimit: int32(coverage.ProbeLimit), AnalysisCode: coverage.AnalysisCode}
	for _, file := range coverage.Files {
		wire.Files = append(wire.Files, &githubdpb.PostgresMigrationTrafficFile{
			Path: file.Path, Status: file.Status, Code: file.Code, Budget: postgresMigrationCheckTrafficBudget(file.Budget),
		})
	}
	return wire
}

func postgresMigrationCheckTrafficBudget(budget *api.PostgresMigrationTrafficBudget) *githubdpb.PostgresMigrationTrafficBudget {
	if budget == nil {
		return nil
	}
	return &githubdpb.PostgresMigrationTrafficBudget{Code: budget.Code, Path: budget.Path, Workload: budget.Workload,
		Operation: budget.Operation, LimitMs: budget.LimitMS, ObservedMs: budget.ObservedMS}
}

func postgresMigrationCheckTrafficPhase(phase *api.PostgresMigrationTrafficPhase) *githubdpb.PostgresMigrationTrafficPhase {
	if phase == nil {
		return nil
	}
	sample := func(s *api.PostgresMigrationTrafficSample) *githubdpb.PostgresMigrationTrafficSample {
		if s == nil {
			return nil
		}
		return &githubdpb.PostgresMigrationTrafficSample{Status: s.Status, DurationMs: s.DurationMS,
			LockWaitObserved: s.LockWaitObserved, BlockedByMigration: s.BlockedByMigration}
	}
	return &githubdpb.PostgresMigrationTrafficPhase{Read: sample(phase.Read), Write: sample(phase.Write)}
}

func (l *liveClient) WritePostgresMigrationCheck(ctx context.Context, req *githubdpb.WritePostgresMigrationCheckRequest) error {
	return l.c.WritePostgresMigrationCheck(ctx, req)
}

func (s *server) getPostgresMigrationPullRequest(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.postgresRehearsals == nil || !s.postgresRehearsalRollout.Allows(acct.ID) {
		s.notFound(w, "no such pull request rehearsal")
		return
	}
	number, err := strconv.ParseInt(r.PathValue("number"), 10, 64)
	if err != nil || number <= 0 {
		api.WriteProblem(w, api.ErrValidation("provide a positive pull request number"))
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	binding, err := s.store.GetGithubInstallBindingForApp(r.Context(), app.ID, app.AccountID)
	if errors.Is(err, state.ErrNotFound) || err == nil && (!ci.ValidID(binding.BindingID) || binding.AccountID != acct.ID) {
		s.notFound(w, "no such pull request rehearsal")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the app's GitHub binding"))
		return
	}
	result, err := s.postgresMigrationPullRequests().Get(r.Context(), app, binding, number)
	if errors.Is(err, pgx.ErrNoRows) {
		s.notFound(w, "no such pull request rehearsal")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the pull request rehearsal"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, result)
}

// The GitHub check links to immutable evidence behind the dashboard session.
func (s *server) dashboardPostgresMigrationRun(w http.ResponseWriter, r *http.Request) {
	acct, ok := AccountFrom(r.Context())
	if !ok {
		writeDashboardUnauthorized(w, r)
		return
	}
	app, err := s.store.AppBySlug(r.Context(), r.PathValue("slug"))
	if err != nil || !dashboardAppOwner(r, &acct, app) {
		http.NotFound(w, r)
		return
	}
	s.getPostgresMigrationRehearsal(w, r, acct)
}
