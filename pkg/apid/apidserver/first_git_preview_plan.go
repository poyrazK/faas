package apidserver

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/hostingconfig"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

const firstGitPreviewMaxInput = 8192

type firstGitPreviewPlan struct {
	freshProbe         bool
	production         bool
	activateProduction bool
	activationReview   string
	AccountID          string     `json:"account_id"`
	AttemptID          string     `json:"attempt_id"`
	Repo               string     `json:"repository"`
	RepoID             int64      `json:"repository_id"`
	InstallID          int64      `json:"installation_id"`
	PR                 int        `json:"pr_number"`
	Base               string     `json:"base_branch"`
	RequiredKeys       []string   `json:"required_keys,omitempty"`
	PRPreviewID        *uuid.UUID `json:"pr_preview_id,omitempty"`
	ReopenPRPreview    bool       `json:"reopen_pr_preview,omitempty"`
	// PinnedStart is the start command the plan request confirmed for a
	// repository whose own is missing or guessed (ADR-20261218222848
	// amendment 1). It becomes the parent app's start command.
	PinnedStart string              `json:"pinned_start_command,omitempty"`
	Receipt     api.FirstGitPreview `json:"review"`
}

func (p firstGitPreviewPlan) parentID() uuid.UUID {
	return uuid.NewSHA1(uuid.NameSpaceURL, fmt.Appendf(nil, "gregale:first-git-preview:parent:%s:%d:%s", p.AccountID, p.RepoID, p.Receipt.SourceRoot))
}

func (p firstGitPreviewPlan) previewID() uuid.UUID {
	if p.PR == 0 {
		return uuid.NewSHA1(p.parentID(), []byte("repository/"+p.AttemptID))
	}
	if p.PRPreviewID != nil {
		return *p.PRPreviewID
	}
	return uuid.NewSHA1(p.parentID(), fmt.Appendf(nil, "pull/%d", p.PR))
}

func (s *server) planFirstGitPreview(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	var input api.FirstGitPreviewPlanRequest
	if !httpkit.DecodeJSONLimit(w, r, &input, firstGitPreviewMaxInput) {
		return
	}
	p, prob := s.reviewFirstGitPreview(r, acct, input)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	key := hostHMACKeyBytes()
	if len(key) == 0 {
		api.WriteProblem(w, api.ErrCapacity("first preview review is unavailable"))
		return
	}
	p.Receipt.OperationID = p.sign(key)
	store, ok := s.store.(state.FirstGitReviewStore)
	if !ok || store.SaveFirstGitReview(r.Context(), acct.ID, state.FirstGitReviewRecord{
		AttemptID: p.AttemptID, OperationID: p.Receipt.OperationID,
		ExpiresAt: p.Receipt.ReviewExpires.Add(api.FirstGitPreviewReceiptTTL),
	}) != nil {
		api.WriteProblem(w, api.ErrCapacity("could not save the first preview review"))
		return
	}
	writeFirstGitReceipt(w, p.Receipt)
}

// Mark the review submitted before any deployment can be accepted from it,
// so the account's review cap can never drop a review with a build behind it.
func (s *server) submitFirstGitReview(ctx context.Context, acct state.Account, p firstGitPreviewPlan) *api.Problem {
	store, ok := s.store.(state.FirstGitReviewStore)
	if !ok || store.SubmitFirstGitReview(ctx, acct.ID, state.FirstGitReviewRecord{
		AttemptID: p.AttemptID, OperationID: p.Receipt.OperationID,
		ExpiresAt: p.Receipt.ReviewExpires.Add(api.FirstGitPreviewReceiptTTL),
	}) != nil {
		return api.ErrCapacity("could not record the first preview submission")
	}
	return nil
}

// firstGitPreviewWorkload selects the one workload to deploy: the named
// source root, or the only confident workload in the repository. Off the
// first_git_frameworks flag only FastAPI qualifies (ADR-20261218222848).
//
// needsStart reports a supported framework whose start command is missing or
// only guessed: the caller pins a reviewed command or refuses.
func (s *server) firstGitPreviewWorkload(r *http.Request, acct state.Account, out *api.FirstGitPreview, spool string) (profile frameworkprofile.Profile, needsStart bool, problem *api.Problem) {
	accept, kind := frameworkprofile.IsFastAPI, "FastAPI"
	if s.platformFlagFor(platformflags.FirstGitFrameworks, flagSubject(r, acct)) {
		accept, kind = frameworkprofile.IsServerFramework, "HTTP server"
	}
	if out.SourceRoot != "" {
		profile, err := frameworkprofile.AnalyzeTarballAtRoot(spool, out.SourceRoot)
		if err != nil || !api.ValidPreviewReproductionRoot(out.SourceRoot) || !accept(profile.Framework) {
			return profile, false, api.ErrValidation(fmt.Sprintf("the source root is not a supported %s workload", kind))
		}
		return profile, !frameworkprofile.ConfidentWorkload(profile, accept), nil
	}
	workloads, err := frameworkprofile.DiscoverWorkloadsInTarball(spool, accept)
	if err != nil {
		return frameworkprofile.Profile{}, false, api.ErrValidation(fmt.Sprintf("select a single %s workload with --source-root or source_root", kind))
	}
	switch len(workloads) {
	case 0:
		// A root that is a supported framework with a guessed or missing
		// start command can still deploy with a reviewed, pinned command.
		if profile, err := frameworkprofile.AnalyzeTarballAtRoot(spool, ""); err == nil && accept(profile.Framework) {
			out.SourceRoot = "."
			return profile, true, nil
		}
		return frameworkprofile.Profile{}, false, api.ErrValidation(fmt.Sprintf("the repository does not identify a complete %s workload; pass --source-root or source_root", kind))
	case 1:
		if !api.ValidPreviewReproductionRoot(workloads[0].Root) {
			return frameworkprofile.Profile{}, false, api.ErrValidation(fmt.Sprintf("select a single %s workload with --source-root or source_root", kind))
		}
		out.SourceRoot = workloads[0].Root
		return workloads[0].Profile, false, nil
	}
	problem = api.ErrValidation(fmt.Sprintf("the repository has %d %s workloads; re-plan with source_root set to one of workload_candidates", len(workloads), kind))
	for _, w := range workloads {
		problem.WorkloadCandidates = append(problem.WorkloadCandidates, api.FirstGitWorkloadCandidate{
			SourceRoot: w.Root, Framework: w.Profile.Framework, StartCommand: frameworkprofile.DeployedStartCommand(w.Profile),
		})
	}
	return frameworkprofile.Profile{}, false, problem
}

// firstGitStartCommand settles the start command of a workload whose own is
// missing or guessed. A parent app keeps the command it was first reviewed
// with; otherwise the plan request must confirm one. Without it the plan is
// refused with the guess, so a person or agent can confirm or replace it.
func (s *server) firstGitStartCommand(ctx context.Context, p *firstGitPreviewPlan, profile frameworkprofile.Profile, needsStart bool) *api.Problem {
	parent, err := s.store.AppByID(ctx, p.parentID().String())
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return api.ErrCapacity("could not read the first Git app")
	}
	existing := ""
	if err == nil {
		existing = strings.TrimSpace(parent.StartCommand)
	}
	switch {
	case existing != "" && (p.PinnedStart == "" || p.PinnedStart == existing):
		p.PinnedStart = existing
	case existing != "" || err == nil && p.PinnedStart != "":
		// Production may already run this app: never change its command here.
		return api.ErrValidation("this app already exists with a different start command; set it in gregale.yaml (hosting.start) instead of start_command")
	case err == nil && needsStart:
		return firstGitEntrypointProblem(profile)
	case !needsStart && p.PinnedStart != "":
		return api.ErrValidation("the repository already declares its start command; omit start_command")
	case needsStart && p.PinnedStart == "":
		return firstGitStartCommandRequired(profile)
	}
	if p.PinnedStart != "" {
		p.Receipt.StartCommand, p.Receipt.StartCommandPinned = p.PinnedStart, true
	}
	return nil
}

func firstGitEntrypointProblem(profile frameworkprofile.Profile) *api.Problem {
	detail := "the source root did not identify a complete entrypoint"
	if hint := frameworkprofile.StartCommandHint(profile); hint != "" {
		detail += "; " + hint
	}
	return api.ErrValidation(detail)
}

func firstGitStartCommandRequired(profile frameworkprofile.Profile) *api.Problem {
	detail := "the source root has no start command Gregale can trust; re-plan with start_command to confirm suggested_start_command or another command"
	if hint := frameworkprofile.StartCommandHint(profile); hint != "" {
		detail += ", or " + hint
	}
	problem := api.ErrValidation(detail)
	problem.StartCommandRequired = true
	problem.SuggestedStartCommand = frameworkprofile.DeployedStartCommand(profile)
	return problem
}

func (s *server) reviewFirstGitPreview(r *http.Request, acct state.Account, input api.FirstGitPreviewPlanRequest) (firstGitPreviewPlan, *api.Problem) {
	var p firstGitPreviewPlan
	repo, number, problem := firstGitPreviewSource(input)
	if problem != nil {
		return p, problem
	}
	root := input.SourceRoot
	if root == "" && number > 0 {
		root = "."
	}
	if root != "" && !api.ValidPreviewReproductionRoot(root) ||
		input.CheckPath != "" && !api.ValidDeploymentResponseCheckPath(input.CheckPath) {
		return p, api.ErrValidation("provide a repository-relative source root and app-relative GET path")
	}
	pinned := strings.TrimSpace(input.StartCommand)
	if err := (hostingconfig.Config{Start: pinned}).Validate(); err != nil {
		return p, api.ErrValidation("start_command: " + err.Error())
	}
	ctx := r.Context()
	install, problem := s.resolveRepositoryInstallation(ctx, acct.ID, repo)
	if problem != nil {
		return p, problem
	}
	repository, problem := s.sourceReviewRepository(ctx, acct.ID, install, repo)
	if problem != nil {
		return p, problem
	}
	p = firstGitPreviewPlan{AccountID: acct.ID, PinnedStart: pinned,
		Repo: repository.FullName, RepoID: repository.ID, InstallID: install, PR: number}
	p.Base = repository.DefaultBranch
	p.Receipt = api.FirstGitPreview{Status: "review_required",
		SourceRoot: root, CheckPath: input.CheckPath, Visibility: api.AppVisibilityInternal,
		PreviewAppLimit: api.MustLimitsFor(acct.Plan).PreviewApps}
	if p.PR == 0 {
		head, problem := s.firstGitPreviewBranchHead(ctx, p)
		if problem != nil {
			return p, problem
		}
		p.Receipt.RepositoryURL = "https://github.com/" + p.Repo
		p.Receipt.CommitSHA = head
		if input.CheckPath != "" && !api.ValidPreviewReviewPath(input.CheckPath) {
			return p, api.ErrValidation("use an app-relative verification path without a query")
		}
	} else {
		pr, problem := s.firstGitPreviewHead(ctx, p)
		if problem != nil {
			return p, problem
		}
		p.Base = pr.BaseBranch
		p.Receipt.PullRequest = fmt.Sprintf("https://github.com/%s/pull/%d", p.Repo, p.PR)
		p.Receipt.CommitSHA = pr.HeadSHA
	}
	p.Receipt.BaseBranch = p.Base
	if problem := s.inspectFirstGitPreviewSource(r, acct, &p); problem != nil {
		return p, problem
	}
	if problem := s.firstGitRepositoryPreviewQuota(ctx, acct, &p); problem != nil {
		return p, problem
	}
	return p, nil
}

func firstGitPreviewSource(input api.FirstGitPreviewPlanRequest) (string, int, *api.Problem) {
	if (input.PullRequest == "") == (input.RepositoryURL == "") {
		return "", 0, api.ErrValidation("provide one connected GitHub repository URL or pull request URL")
	}
	if input.RepositoryURL != "" {
		repo := api.NormalizePreviewReleaseRepository(input.RepositoryURL)
		if repo == "" || len(repo) > api.CIRepositoryMaxBytes {
			return "", 0, api.ErrValidation("provide a connected GitHub repository URL")
		}
		return repo, 0, nil
	}
	repo, number, err := api.ParseGitHubPullRequestURL(input.PullRequest)
	if err != nil || len(repo) > api.CIRepositoryMaxBytes {
		return "", 0, api.ErrValidation("provide a GitHub pull request URL")
	}
	return repo, number, nil
}

func (s *server) firstGitPreviewBranchHead(ctx context.Context, p firstGitPreviewPlan) (string, *api.Problem) {
	_, head, problem := s.firstGitPreviewRepositoryBranchHead(ctx, p)
	return head, problem
}

func (s *server) firstGitPreviewRepositoryBranchHead(ctx context.Context, p firstGitPreviewPlan) (Repo, string, *api.Problem) {
	ctx, cancel := context.WithTimeout(ctx, api.CIGitHubRPCSeconds*time.Second)
	defer cancel()
	repo, problem := s.sourceReviewRepository(ctx, p.AccountID, p.InstallID, p.Repo)
	if problem != nil {
		return Repo{}, "", problem
	}
	if repo.ID != p.RepoID || !api.ValidGitHubPushBranch(p.Base) || repo.DefaultBranch != p.Base {
		return Repo{}, "", api.ErrSourceRefStale("the repository identity or default branch changed; review the repository again")
	}
	branches, ok := s.githubd.(interface {
		GetBranchHead(context.Context, string, int64, string, string) (string, bool, error)
	})
	if !ok {
		return Repo{}, "", api.ErrSourceRefUnavailable("GitHub branch resolution is unavailable")
	}
	head, found, err := branches.GetBranchHead(ctx, p.AccountID, p.InstallID, p.Repo, p.Base)
	if err != nil || !found || !isCanonicalCommitSHA(head) {
		return Repo{}, "", api.ErrSourceRefUnavailable("could not resolve the repository's default branch")
	}
	return repo, head, nil
}

func (s *server) firstGitPreviewHead(ctx context.Context, p firstGitPreviewPlan) (ci.PullRequestState, *api.Problem) {
	ctx, cancel := context.WithTimeout(ctx, api.CIGitHubRPCSeconds*time.Second)
	defer cancel()
	binding := ci.GitHubBinding{
		AccountID: p.AccountID, Repository: p.Repo,
		GitHubBindingRequest: ci.GitHubBindingRequest{InstallationID: p.InstallID, RepositoryID: p.RepoID},
	}
	pr, err := s.resolveCIAutomationPullRequest(ctx, binding, p.PR)
	if err != nil || !pr.Valid(int64(p.PR)) {
		return pr, api.ErrSourceRefUnavailable("could not read the pull request through the connected GitHub installation")
	}
	if pr.State != "open" || pr.BaseRepositoryID != p.RepoID || pr.HeadRepositoryID != p.RepoID ||
		!strings.EqualFold(pr.BaseRepository, p.Repo) || !strings.EqualFold(pr.HeadRepository, p.Repo) {
		return pr, api.ErrSourceRefStale("first previews require an open pull request from a branch in the connected repository")
	}
	return pr, nil
}

func (s *server) inspectFirstGitPreviewSource(r *http.Request, acct state.Account, p *firstGitPreviewPlan) *api.Problem {
	limits := api.MustLimitsFor(acct.Plan)
	stream, problem := s.streamSourceTarball(r.Context(), acct.ID, p.InstallID, p.Repo, p.Receipt.CommitSHA, int64(limits.SourceTarballMaxMB)*1024*1024)
	if problem != nil {
		return problem
	}
	spool, size, problem := validateAndSpool(stream.Body, limits)
	closeErr := stream.Body.Close()
	if spool != "" {
		defer func() { _ = os.Remove(spool) }()
	}
	if stream.Stats != nil && stream.Stats.Truncated {
		return api.ErrSourceTooLarge(limits, size)
	}
	if closeErr != nil || stream.Stats == nil || stream.Stats.Err != nil {
		return api.ErrSourceRefUnavailable("could not read the selected Git commit")
	}
	if problem != nil {
		return problem
	}
	if stream.Stats.ResolvedCommitSHA != p.Receipt.CommitSHA || stream.Stats.BytesStreamed != size {
		return api.ErrSourceRefStale("GitHub did not return the selected commit")
	}
	return s.describeFirstGitPreviewSource(r, acct, p, spool)
}

func (s *server) describeFirstGitPreviewSource(r *http.Request, acct state.Account, p *firstGitPreviewPlan, spool string) *api.Problem {
	out := &p.Receipt
	profile, needsStart, problem := s.firstGitPreviewWorkload(r, acct, out, spool)
	if problem != nil {
		return problem
	}
	attempt, err := uuid.NewV7()
	if err != nil {
		return api.ErrCapacity("could not create a first Git review")
	}
	p.AttemptID = strings.ReplaceAll(attempt.String(), "-", "")
	sec, nsec := attempt.Time().UnixTime()
	expires := time.Unix(sec, nsec).UTC().Add(api.FirstGitPreviewReviewTTL)
	out.ReviewExpires = &expires
	out.App = "git-preview-" + strings.ReplaceAll(p.parentID().String(), "-", "")[:20]
	if p.PR == 0 {
		out.PreviewApp = api.RepositoryPreviewSlugPrefix + strings.ReplaceAll(p.previewID().String(), "-", "")[:20]
	} else {
		out.PreviewApp = fmt.Sprintf("pr-%d-%s", p.PR, out.App)
		if problem := s.pinFirstGitPRPreview(r.Context(), p); problem != nil {
			return problem
		}
	}
	out.Framework, out.StartCommand = profile.Framework, profile.StartCommand
	if problem := s.firstGitStartCommand(r.Context(), p, profile, needsStart); problem != nil {
		return problem
	}
	if out.CheckPath == "" {
		out.CheckPath = "/"
		if !profile.HealthDefaulted && api.ValidDeploymentResponseCheckPath(profile.HealthPath) &&
			(p.PR > 0 || api.ValidPreviewReviewPath(profile.HealthPath)) {
			out.CheckPath = profile.HealthPath
		}
	}
	keys, err := sourceRequiredSecrets(spool, out.SourceRoot)
	if err != nil {
		return api.ErrValidation("the source root has an invalid .gregale/required-secrets.json")
	}
	app := state.App{ID: p.parentID().String(), AccountID: p.AccountID, Slug: out.App, RootDir: out.SourceRoot}
	dependencies, err := sourcePostgresDependencies(spool, app, api.PreviewEnvScope, api.DefaultEnvScope)
	if err != nil || len(dependencies) != 0 {
		return api.ErrValidation("first Git previews require a workload without managed PostgreSQL declarations")
	}
	p.RequiredKeys = keys
	return s.firstGitPreviewConfiguration(r.Context(), p)
}

func (s *server) firstGitPreviewConfiguration(ctx context.Context, p *firstGitPreviewPlan) *api.Problem {
	missing, problem := s.missingFirstGitPreviewSecrets(ctx, p.AccountID, p.parentID().String(), api.PreviewEnvScope, p.RequiredKeys)
	if problem != nil {
		return problem
	}
	p.Receipt.Status, p.Receipt.MissingKeys = "review_required", missing
	if len(missing) != 0 {
		p.Receipt.Status = "configuration_required"
	}
	return nil
}

func (s *server) missingFirstGitPreviewSecrets(ctx context.Context, accountID, appID, scope string, keys []string) ([]string, *api.Problem) {
	if len(keys) == 0 {
		return nil, nil
	}
	secrets, err := s.store.ListAppSecretsInScope(ctx, accountID, appID, scope)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return nil, api.ErrCapacity("could not read preview secret names")
	}
	present := make(map[string]bool, len(secrets))
	for _, secret := range secrets {
		present[secret.Key] = true
	}
	var missing []string
	for _, key := range keys {
		if !present[key] {
			missing = append(missing, key)
		}
	}
	return missing, nil
}

func (p firstGitPreviewPlan) sign(key []byte) string {
	// The start command is displayed during review. The pinned Git commit
	// already captures it, so the portable operation does not carry it.
	p.Receipt.StartCommand = ""
	p.Receipt.MissingKeys = nil // Re-read scoped metadata when the caller resumes.
	p.Receipt.Quota = nil
	payload, _ := json.Marshal(p)
	mac := firstGitPreviewMAC(key, payload)
	return base64.RawURLEncoding.EncodeToString(payload) + "." + hex.EncodeToString(mac)
}

func (p firstGitPreviewPlan) receiptExpired(now time.Time) bool {
	return !now.Before(p.Receipt.ReviewExpires.Add(api.FirstGitPreviewReceiptTTL))
}

func expiredFirstGitPreview() *api.Problem {
	return api.NewProblem(http.StatusGone, "first_preview_expired", "First preview expired", "review a new Git preview")
}

func decodeFirstGitPreview(operation string, key []byte, acct state.Account) (firstGitPreviewPlan, *api.Problem) {
	var p firstGitPreviewPlan
	body, signature, ok := strings.Cut(operation, ".")
	payload, err := base64.RawURLEncoding.DecodeString(body)
	mac, macErr := hex.DecodeString(signature)
	if len(key) == 0 || !ok || err != nil || macErr != nil || !hmac.Equal(mac, firstGitPreviewMAC(key, payload)) ||
		json.Unmarshal(payload, &p) != nil || p.AccountID != acct.ID || p.Receipt.ReviewExpires == nil ||
		!api.ValidDeploymentAttemptID(p.AttemptID) {
		return p, api.ErrValidation("provide a first preview operation ID reviewed for this account")
	}
	p.Receipt.OperationID = operation
	return p, nil
}

func firstGitPreviewMAC(key, payload []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("gregale:first-git-preview:v1\x00"))
	_, _ = mac.Write(payload)
	return mac.Sum(nil)
}
