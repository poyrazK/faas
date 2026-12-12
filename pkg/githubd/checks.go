// Checks API writer (slice 8, ADR-012).
//
// Every state transition in the build pipeline writes a check-run
// back to GitHub so the commit's "✓" / "✗" icon updates
// immediately. The phase mapping is:
//
//	CheckPhaseQueued    → "queued"
//	CheckPhaseBuilding  → "in_progress"
//	CheckPhaseLive      → "completed" / "success"
//	CheckPhaseFailed    → "completed" / "failure"
//
// GitHub requires idempotent check-run writes to avoid creating
// duplicates on retry. We persist the (repo, sha, check-name) → run ID
// mapping so every phase for one app updates the same Check Run. Subsequent calls hit
// PATCH /repos/{owner}/{repo}/check-runs/{id} instead of POSTing
// a new one.
package githubd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/githubscope"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/wire"
)

// ChecksWriter is the business seam. The real impl is ChecksAPI;
// tests inject a recording fake.
type ChecksWriter interface {
	WriteCheck(ctx context.Context, repoFullName, commitSHA string, phase githubdgrpc.CheckPhase, logsURL, summary string) error
}

// BindingsLookup is the seam that closes review finding #1+#2: it
// maps a repo full-name to the installation_id whose per-install
// access token the Checks writer should use. Production wires it
// to pkg/state.Store.InstallationIDForRepo; tests can pass a stub
// that returns a fixed id or ErrNotFound.
//
// The split-out interface (rather than depending on pkg/state
// directly) keeps the githubd package independent of the apid
// package's persistence layer — a slice 8 architectural decision
// that survives even after the bindings live in Postgres.
type BindingsLookup interface {
	InstallationIDForRepo(ctx context.Context, repoFullName string) (int64, error)
}

type CheckRunStore interface {
	CheckRunID(ctx context.Context, repoFullName, commitSHA, checkName string) (int64, error)
	SaveCheckRunID(ctx context.Context, repoFullName, commitSHA, checkName string, id int64) error
}

// GitHubDeploymentStore persists the GitHub Deployment identity associated
// with one durable Gregale deployment. The local deployment row is the
// source of truth; this mapping makes every later lifecycle update a PATCH-
// equivalent status POST against the same GitHub Deployment instead of
// creating one row per phase.
type GitHubDeploymentStore interface {
	GitHubDeploymentID(ctx context.Context, deploymentID string) (int64, error)
	SaveGitHubDeploymentID(ctx context.Context, deploymentID string, githubDeploymentID int64) error
}

var ErrGitHubDeploymentNotFound = errors.New("githubd: github deployment not found")

// GitHubDeploymentUpdate is the provider-facing projection of one durable
// deployment transition. Status uses Gregale's durable vocabulary; the
// writer maps it to GitHub's queued/in_progress/success/failure/inactive
// states.
const DeploymentTaskStageBrowser = "gregale-stage-browser"

type GitHubDeploymentUpdate struct {
	Task              string
	LocalDeploymentID string
	InstallationID    int64
	RepoFullName      string
	CommitSHA         string
	Ref               string
	Environment       string
	Status            string
	// RolloutState is the safe-release state layered on top of the
	// deployment build state. A live deployment can still be rolling
	// out; GitHub must not report success until the ladder is complete.
	RolloutState         string
	CanaryStep           int
	CanaryTotalSteps     int
	TrafficPercent       int
	RolloutAbortedReason string
	Description          string
	// Provenance is copied from the durable Gregale deployment row so
	// GitHub's deployment timeline answers who/why/which PR without a
	// second Gregale API lookup.
	DeployedBy            string
	PRNumber              int
	Reason                string
	Tag                   string
	TargetURL             string
	EnvironmentURL        string
	LogURL                string
	TransientEnvironment  bool
	ProductionEnvironment bool
	StagedCheckApp        string
	StagedCheckSelector   string
	StagedCheckReady      bool
}

// ChecksAPI writes check-runs to api.github.com.
type ChecksAPI struct {
	Tokens      *TokenCache // provides the installation token per installation_id
	HTTP        HTTPClient
	Bindings    BindingsLookup // repo → installation_id (review finding #1+#2 closure)
	CheckRuns   CheckRunStore
	Deployments GitHubDeploymentStore
	// AppID is the GitHub App's ID. With it, the preview status comment
	// upsert adopts only comments GitHub attributes to this App.
	AppID int64
	// Ops and Log, when set, count and report Deployments API calls GitHub
	// refuses for lack of permission (ErrGitHubDeploymentsForbidden).
	Ops *wire.OpsMetrics
	Log *slog.Logger

	forbiddenMu       sync.Mutex
	forbiddenLoggedAt time.Time
}

// ErrGitHubDeploymentsForbidden marks a Deployments API call GitHub refused
// with 403 outside a rate limit: the App lacks the Deployments permission, or
// an installation has not accepted it yet. A GitHub Deployment only adds the
// PR's environment link, so callers skip it and still write the Check Run and
// the preview comment, which need only Checks and Issues.
var ErrGitHubDeploymentsForbidden = errors.New("githubd: GitHub App is not permitted to write deployments")

// deploymentsForbiddenLogEvery bounds the missing-permission warning: every
// deployment transition hits it until the App's permission is fixed.
const deploymentsForbiddenLogEvery = 10 * time.Minute

// githubDeploymentsResponseError describes a non-success Deployments API
// response. A 403 that is not a rate limit wraps ErrGitHubDeploymentsForbidden.
func githubDeploymentsResponseError(op string, resp *http.Response) error {
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	err := fmt.Errorf("githubd: %s: status=%d body=%s", op, resp.StatusCode, strings.TrimSpace(string(respBody)))
	if resp.StatusCode != http.StatusForbidden ||
		resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != "" {
		return err
	}
	return fmt.Errorf("%w: %w", ErrGitHubDeploymentsForbidden, err)
}

func (c *ChecksAPI) observeDeploymentsForbidden(update GitHubDeploymentUpdate, dur time.Duration) {
	if c.Ops != nil {
		c.Ops.ObserveCode("github_deployment", "forbidden", dur)
	}
	if c.Log == nil {
		return
	}
	now := time.Now()
	c.forbiddenMu.Lock()
	quiet := !c.forbiddenLoggedAt.IsZero() && now.Sub(c.forbiddenLoggedAt) < deploymentsForbiddenLogEvery
	if !quiet {
		c.forbiddenLoggedAt = now
	}
	c.forbiddenMu.Unlock()
	if quiet {
		return
	}
	c.Log.Warn("githubd: GitHub refused a deployment write; grant the App Deployments read and write (docs/ops/github-app.md). Check Runs and PR comments are still written.",
		"installation_id", update.InstallationID, "repo", logsanitize.Field(update.RepoFullName),
		"deployment_id", logsanitize.Field(update.LocalDeploymentID))
}

func (c *ChecksAPI) WithCheckRunStore(store CheckRunStore) *ChecksAPI {
	c.CheckRuns = store
	return c
}

func (c *ChecksAPI) WithGitHubDeploymentStore(store GitHubDeploymentStore) *ChecksAPI {
	c.Deployments = store
	return c
}

// NewChecksAPI builds a ChecksAPI. tokens may be nil for tests
// that don't exercise the HTTP path. bindings may be nil only when
// tokens is also nil — the gRPC checks path always needs both.
// We refuse the (nil, nil) combo explicitly so a missing wiring
// fails fast at startup rather than at first check-run write.
func NewChecksAPI(tokens *TokenCache, hc HTTPClient, bindings BindingsLookup) (*ChecksAPI, error) {
	if hc == nil {
		hc = NewHTTPClient()
	}
	if tokens == nil && bindings != nil {
		return nil, fmt.Errorf("githubd: ChecksAPI: tokens=nil with bindings!=nil is not a valid configuration")
	}
	return &ChecksAPI{Tokens: tokens, HTTP: hc, Bindings: bindings}, nil
}

// checkRunRequest is the body shape POST /repos/{o}/{r}/check-runs
// expects. We only fill the fields github cares about for the
// commit-icon update.
type checkRunRequest struct {
	acknowledgedID *int64
	Name           string          `json:"name,omitempty"`
	HeadSHA        string          `json:"head_sha,omitempty"`
	Status         string          `json:"status,omitempty"`
	Conclusion     string          `json:"conclusion,omitempty"`
	DetailsURL     string          `json:"details_url,omitempty"`
	Output         *checkRunOutput `json:"output,omitempty"`
	ExternalID     string          `json:"external_id,omitempty"`
}

type checkRunOutput struct {
	Title       string            `json:"title"`
	Summary     string            `json:"summary"`
	Text        string            `json:"text,omitempty"`
	Annotations []checkAnnotation `json:"annotations,omitempty"`
}

type checkAnnotation struct {
	Path      string `json:"path"`
	StartLine int32  `json:"start_line"`
	EndLine   int32  `json:"end_line"`
	Level     string `json:"annotation_level"`
	Message   string `json:"message"`
	Title     string `json:"title"`
}

// checkRunResponse is the shape GitHub returns from POST/PATCH.
type checkRunResponse struct {
	ID      int64           `json:"id"`
	HeadSHA string          `json:"head_sha"`
	Name    string          `json:"name"`
	Output  *checkRunOutput `json:"output"`
}

type githubDeploymentResponse struct {
	ID          int64           `json:"id"`
	SHA         string          `json:"sha"`
	Environment string          `json:"environment"`
	Description string          `json:"description"`
	Task        string          `json:"task"`
	Payload     json.RawMessage `json:"payload"`
}

type githubDeploymentRequest struct {
	Ref                   string            `json:"ref"`
	Task                  string            `json:"task,omitempty"`
	AutoMerge             bool              `json:"auto_merge"`
	RequiredContexts      []string          `json:"required_contexts"`
	Payload               map[string]string `json:"payload,omitempty"`
	Environment           string            `json:"environment"`
	Description           string            `json:"description"`
	TransientEnvironment  bool              `json:"transient_environment"`
	ProductionEnvironment bool              `json:"production_environment"`
}

type githubDeploymentStatusRequest struct {
	State          string `json:"state"`
	TargetURL      string `json:"target_url,omitempty"`
	LogURL         string `json:"log_url,omitempty"`
	Description    string `json:"description,omitempty"`
	EnvironmentURL string `json:"environment_url,omitempty"`
	Environment    string `json:"environment,omitempty"`
	AutoInactive   bool   `json:"auto_inactive,omitempty"`
}

// writeCheckRun creates the first Check Run for a commit and PATCHes that same
// run for subsequent phases when durable identity storage is configured.
func (c *ChecksAPI) writeCheckRun(ctx context.Context, repoFullName, commitSHA, checkName string, payload checkRunRequest) error {
	token, err := c.tokensForRepo(ctx, repoFullName)
	if err != nil {
		return err
	}
	return c.writeCheckRunWithToken(ctx, token, repoFullName, commitSHA, checkName, payload)
}

func (c *ChecksAPI) writeCheckRunForInstallation(ctx context.Context, installationID int64, repoFullName, commitSHA, checkName string, payload checkRunRequest) error {
	if c.Tokens == nil || installationID <= 0 {
		return fmt.Errorf("githubd: installation-scoped check token is not configured")
	}
	token, err := c.Tokens.Token(ctx, installationID)
	if err != nil {
		return fmt.Errorf("githubd: get install token (install=%d): %w", installationID, err)
	}
	return c.writeCheckRunWithToken(ctx, token, repoFullName, commitSHA, checkName, payload)
}

func (c *ChecksAPI) writeCheckRunWithToken(ctx context.Context, token, repoFullName, commitSHA, checkName string, payload checkRunRequest) error {
	if tag := githubscope.Tag(ctx); tag != "" {
		checkName += " / " + tag
		payload.Name = checkName
		payload.ExternalID += "/" + tag
	}

	return c.upsertCheckRun(ctx, token, repoFullName, commitSHA, checkName, payload, c.CheckRuns, false)
}

func (c *ChecksAPI) upsertCheckRun(ctx context.Context, token, repoFullName, commitSHA, key string, payload checkRunRequest, runs CheckRunStore, recoverCreate bool) error {
	method := http.MethodPost
	endpoint := fmt.Sprintf("%s/repos/%s/check-runs", GitHubAPI, repoFullName)
	existingID := int64(0)
	if runs != nil {
		id, err := runs.CheckRunID(ctx, repoFullName, commitSHA, key)
		if errors.Is(err, ErrCheckRunNotFound) && recoverCreate {
			id, err = c.recoverProductionCheckID(ctx, token, repoFullName, payload)
		}
		if err != nil && !errors.Is(err, ErrCheckRunNotFound) {
			return err
		}
		if id > 0 {
			existingID = id
			method = http.MethodPatch
			endpoint = fmt.Sprintf("%s/repos/%s/check-runs/%d", GitHubAPI, repoFullName, id)
			payload.HeadSHA = "" // update-check-run does not accept head_sha
		}
	}
	if payload.acknowledgedID != nil && (existingID == 0 || *payload.acknowledgedID > 0 && *payload.acknowledgedID != existingID) {
		return ErrCheckRunNotFound
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	setCheckRunHeaders(req, token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("githubd: write check-run: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		return fmt.Errorf("githubd: write check-run: status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	var out checkRunResponse
	if err := decodeGitHubJSON(resp.Body, &out); err != nil {
		// Older test doubles returned an empty 201 body. GitHub returns the
		// created object, which is required only when durable identity is wired.
		if runs != nil || errors.Is(err, ErrGitHubResponseTooLarge) {
			return fmt.Errorf("githubd: decode check-run response: %w", err)
		}
		return nil
	}
	if payload.acknowledgedID != nil {
		if resp.StatusCode != http.StatusOK || out.ID != existingID || !strings.EqualFold(out.HeadSHA, commitSHA) ||
			out.Output == nil || out.Output.Summary != payload.Output.Summary {
			return fmt.Errorf("githubd: GitHub did not acknowledge the exact preview check update")
		}
		*payload.acknowledgedID = out.ID
		return nil
	}
	if out.ID == 0 {
		out.ID = existingID
	}
	if recoverCreate && out.ID <= 0 {
		return fmt.Errorf("githubd: GitHub did not return a production check-run ID")
	}
	if runs != nil && out.ID != 0 {
		if err := runs.SaveCheckRunID(ctx, repoFullName, commitSHA, key, out.ID); err != nil {
			return err
		}
	}
	return nil
}

func setCheckRunHeaders(req *http.Request, token string) {
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "faas-githubd/1.0")
}

// WriteGitHubDeploymentStatus creates (once) and then advances the GitHub
// Deployment corresponding to a durable Gregale deployment. The lookup-before-
// create path closes the retry window where GitHub accepted a create request
// but the response was lost before the local identity could be persisted.
// A refusal for lack of permission returns ErrGitHubDeploymentsForbidden.
func (c *ChecksAPI) WriteGitHubDeploymentStatus(ctx context.Context, update GitHubDeploymentUpdate) error {
	start := time.Now()
	err := c.writeGitHubDeploymentStatus(ctx, update)
	if errors.Is(err, ErrGitHubDeploymentsForbidden) {
		c.observeDeploymentsForbidden(update, time.Since(start))
	}
	return err
}

func (c *ChecksAPI) writeGitHubDeploymentStatus(ctx context.Context, update GitHubDeploymentUpdate) error {
	state, ok := githubDeploymentStateForRollout(update.Status, update.RolloutState, update.CanaryTotalSteps)
	if !ok {
		return nil
	}
	if update.LocalDeploymentID == "" || update.InstallationID <= 0 ||
		update.RepoFullName == "" || update.CommitSHA == "" || update.Environment == "" {
		return fmt.Errorf("githubd: local deployment id, installation, repo, sha, and environment are required")
	}
	if c.Deployments == nil {
		return fmt.Errorf("githubd: github deployment store is not configured")
	}
	token, err := c.installationToken(ctx, update.InstallationID)
	if err != nil {
		return err
	}
	githubID, err := c.ensureGitHubDeployment(ctx, token, update)
	if err != nil {
		return err
	}
	description := truncateGitHubDescription(githubDeploymentDescription(update), githubDescriptionMaxRunes)
	if state == "success" && update.StagedCheckReady {
		description = api.StagedDeploymentCheckReady
		endpoint := fmt.Sprintf("%s/repos/%s/deployments/%d/statuses?per_page=100", GitHubAPI, update.RepoFullName, githubID)
		var statuses []githubDeploymentStatusRequest
		if err := c.readVerificationPage(ctx, token, endpoint, &statuses); err != nil {
			return err
		}
		for _, prior := range statuses {
			if prior.State == "success" && prior.Description == description {
				return nil
			}
		}
	}
	return c.postGitHubDeploymentStatus(ctx, token, update.RepoFullName, githubID, githubDeploymentStatusRequest{
		State:          state,
		TargetURL:      update.TargetURL,
		LogURL:         update.LogURL,
		Description:    description,
		EnvironmentURL: update.EnvironmentURL,
		Environment:    update.Environment,
		AutoInactive:   state == "success" && !update.TransientEnvironment && !update.StagedCheckReady,
	})
}

func (c *ChecksAPI) postGitHubDeploymentStatus(ctx context.Context, token, repo string, githubID int64, status githubDeploymentStatusRequest) error {
	payload, err := json.Marshal(status)
	if err != nil {
		return fmt.Errorf("githubd: marshal github deployment status: %w", err)
	}
	endpoint := fmt.Sprintf("%s/repos/%s/deployments/%d/statuses", GitHubAPI, repo, githubID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	setGitHubHeaders(req, token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("githubd: write github deployment status: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return githubDeploymentsResponseError("write github deployment status", resp)
	}
	return nil
}

func (c *ChecksAPI) ensureGitHubDeployment(ctx context.Context, token string, update GitHubDeploymentUpdate) (int64, error) {
	githubID, lookupErr := c.Deployments.GitHubDeploymentID(ctx, update.LocalDeploymentID)
	switch {
	case lookupErr == nil && githubID > 0:
		return githubID, nil
	case lookupErr != nil && !errors.Is(lookupErr, ErrGitHubDeploymentNotFound):
		return 0, lookupErr
	case lookupErr == nil:
		return 0, fmt.Errorf("githubd: stored github deployment id is invalid")
	}

	// GitHub has no idempotency key for deployment creation. Search by the
	// stable local marker before POSTing so a lost response does not create a
	// duplicate deployment on the next outbox attempt.
	githubID, err := c.findGitHubDeployment(ctx, token, update)
	if err != nil {
		return 0, err
	}
	if githubID == 0 {
		githubID, err = c.createGitHubDeployment(ctx, token, update)
		if err != nil {
			return 0, err
		}
	}
	if err := c.Deployments.SaveGitHubDeploymentID(ctx, update.LocalDeploymentID, githubID); err != nil {
		return 0, err
	}
	return githubID, nil
}

func (c *ChecksAPI) findGitHubDeployment(ctx context.Context, token string, update GitHubDeploymentUpdate) (int64, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/deployments", GitHubAPI, update.RepoFullName)
	query := url.Values{}
	query.Set("sha", update.CommitSHA)
	query.Set("environment", update.Environment)
	query.Set("per_page", "100")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+query.Encode(), nil)
	if err != nil {
		return 0, err
	}
	setGitHubHeaders(req, token)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, fmt.Errorf("githubd: list github deployments: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return 0, githubDeploymentsResponseError("list github deployments", resp)
	}
	var deployments []githubDeploymentResponse
	if err := decodeGitHubJSON(resp.Body, &deployments); err != nil {
		return 0, fmt.Errorf("githubd: decode github deployments: %w", err)
	}
	marker := githubDeploymentMarker(update.LocalDeploymentID)
	for _, deployment := range deployments {
		if deployment.ID != 0 && strings.Contains(deployment.Description, marker) {
			return deployment.ID, nil
		}
	}
	return 0, nil
}

func (c *ChecksAPI) createGitHubDeployment(ctx context.Context, token string, update GitHubDeploymentUpdate) (int64, error) {
	ref := update.Ref
	if ref == "" {
		ref = update.CommitSHA
	}
	providerPayload := map[string]string{
		"gregale_deployment_id": update.LocalDeploymentID,
	}
	if update.StagedCheckApp != "" && update.StagedCheckSelector != "" {
		providerPayload["gregale_check_app"] = update.StagedCheckApp
		providerPayload["gregale_check_selector"] = update.StagedCheckSelector
	}
	if update.DeployedBy != "" {
		providerPayload["gregale_deployed_by"] = compactDeploymentValue(update.DeployedBy)
	}
	if update.PRNumber > 0 {
		providerPayload["gregale_pr_number"] = strconv.Itoa(update.PRNumber)
	}
	if update.Reason != "" {
		providerPayload["gregale_reason"] = compactDeploymentValue(update.Reason)
	}
	if update.Tag != "" {
		providerPayload["gregale_tag"] = compactDeploymentValue(update.Tag)
	}
	task := update.Task
	if task == "" {
		task = "gregale-deploy"
	}
	return c.postGitHubDeployment(ctx, token, update.RepoFullName, githubDeploymentRequest{
		Ref:                   ref,
		Task:                  task,
		AutoMerge:             false,
		RequiredContexts:      []string{},
		Payload:               providerPayload,
		Environment:           update.Environment,
		Description:           githubDeploymentDescription(update) + " (" + githubDeploymentMarker(update.LocalDeploymentID) + ")",
		TransientEnvironment:  update.TransientEnvironment,
		ProductionEnvironment: update.ProductionEnvironment,
	})
}

func (c *ChecksAPI) postGitHubDeployment(ctx context.Context, token, repo string, deployment githubDeploymentRequest) (int64, error) {
	payload, err := json.Marshal(deployment)
	if err != nil {
		return 0, fmt.Errorf("githubd: marshal github deployment: %w", err)
	}
	endpoint := fmt.Sprintf("%s/repos/%s/deployments", GitHubAPI, repo)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return 0, err
	}
	setGitHubHeaders(req, token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return 0, fmt.Errorf("githubd: create github deployment: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return 0, githubDeploymentsResponseError("create github deployment", resp)
	}
	var created githubDeploymentResponse
	if err := decodeGitHubJSON(resp.Body, &created); err != nil {
		return 0, fmt.Errorf("githubd: decode github deployment: %w", err)
	}
	if created.ID <= 0 {
		return 0, fmt.Errorf("githubd: create github deployment returned empty id")
	}
	return created.ID, nil
}

func githubDeploymentMarker(localDeploymentID string) string {
	return "gregale-deployment:" + localDeploymentID
}

// githubDescriptionMaxRunes is GitHub's cap on a deployment status
// description. A longer one is refused with 422 "description is too long
// (maximum is 140 characters)", and the outbox retries it until the update is
// dead (FaasGithubCheckUpdateDead, 2026-11-27: two failed deploys whose error
// text went into the description).
const githubDescriptionMaxRunes = 140

// truncateGitHubDescription cuts s to at most limit runes, ending in "…" when
// it had to cut.
func truncateGitHubDescription(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	if limit <= 0 {
		return ""
	}
	runes := []rune(s)
	return strings.TrimRight(string(runes[:limit-1]), " ·") + "…"
}

// githubDeploymentDescription keeps the GitHub Deployment timeline useful to
// a customer without making the provider payload the source of truth. The
// durable deployment row remains authoritative; this is a compact projection
// that is safe to update on every lifecycle status retry.
func githubDeploymentDescription(update GitHubDeploymentUpdate) string {
	parts := make([]string, 0, 7)
	if base := compactDeploymentValue(update.Description); base != "" {
		parts = append(parts, base)
	}
	if by := compactDeploymentValue(update.DeployedBy); by != "" {
		parts = append(parts, "deployed by "+by)
	}
	if update.PRNumber > 0 {
		parts = append(parts, fmt.Sprintf("PR #%d", update.PRNumber))
	}
	if tag := compactDeploymentValue(update.Tag); tag != "" {
		parts = append(parts, "tag "+tag)
	}
	if reason := compactDeploymentValue(update.Reason); reason != "" {
		parts = append(parts, "reason: "+reason)
	}
	if rollout := compactDeploymentValue(update.RolloutState); rollout != "" && update.CanaryTotalSteps > 0 {
		if update.CanaryTotalSteps > 0 && update.CanaryStep < update.CanaryTotalSteps {
			parts = append(parts, fmt.Sprintf("canary %d/%d (%d%%)", update.CanaryStep, update.CanaryTotalSteps, update.TrafficPercent))
		}
		parts = append(parts, "rollout "+rollout)
	}
	if aborted := compactDeploymentValue(update.RolloutAbortedReason); aborted != "" {
		parts = append(parts, "abort reason: "+aborted)
	}
	return strings.Join(parts, " · ")
}

// compactDeploymentValue prevents user-provided annotation text from
// becoming multi-line provider metadata. The database already enforces the
// annotation length cap; this also protects older rows and test fixtures.
func compactDeploymentValue(value string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
}

func githubDeploymentState(status string) (string, bool) {
	return githubDeploymentStateForRollout(status, "", 0)
}

// githubDeploymentStateForRollout maps both the build state and the safe
// release state to GitHub's deployment vocabulary. The durable deployment
// row remains `live` while a canary is being observed, so looking only at
// status would incorrectly publish a successful deployment too early.
// GitHubDeploymentStatusTornDown is the update status for a deployment whose
// preview app was torn down: GitHub shows its environment inactive.
const GitHubDeploymentStatusTornDown = "torn_down"

func githubDeploymentStateForRollout(status, rolloutState string, canaryTotalSteps int) (string, bool) {
	if status == "live" && canaryTotalSteps > 0 {
		switch rolloutState {
		case "pending", "rolling_out":
			return "in_progress", true
		case "aborted":
			return "failure", true
		}
	}
	switch status {
	case GitHubDeploymentStatusTornDown:
		return "inactive", true
	case "pending":
		return "queued", true
	case "building", "imaging", "snapshotting":
		return "in_progress", true
	case "live", "built":
		return "success", true
	case "failed":
		return "failure", true
	case "cancelled", "superseded":
		return "inactive", true
	default:
		return "", false
	}
}

// prodCheckName is the Check Run name stamped by the production
// push path (issue #432 phase 5, issue #739 push-to-deploy).
// Hoisted to a constant so the preview wrapper can reference
// the same name when overriding it for fork-refusal / preview
// status checks (issue #272 / ADR-094).
const prodCheckName = "faas / build"

// previewCheckName is the Check Run name stamped for every
// PR-preview event (issue #272 / ADR-094). GitHub uses the
// (owner, repo, name) tuple as the dedup key for the Checks
// API, so N pushes to the same PR collide on the same Check
// Run rather than spawning N parallel rows in the PR UI.
//
// The name is distinct from the production-push check name
// ("faas / build") so a commit that's both a production push
// AND a PR preview shows up as two separate rows — the
// production row follows the live deploy, the preview row
// follows the preview app's deploy.
const previewCheckName = "gregale-preview"

// previewCheckConclusionNeutral is the Conclusion value
// stamped when the preview path short-circuits without
// success or failure — currently only the D3 fork-PR refusal.
// GitHub renders neutral checks with a grey "—" icon and a
// click-through to the summary, which is what we want: the
// PR author sees "skipped for security" without an alarming
// red ✗.
const previewCheckConclusionNeutral = "neutral"

// WritePreviewCheck posts a Check Run for the PR-preview
// pipeline (issue #272 / ADR-094). The shape mirrors the
// production WriteCheck HTTP call:
//
//   - Same endpoint, headers, token resolver.
//   - Name is pinned to "gregale-preview" so the PR UI groups
//     successive pushes (opened → synchronize → synchronize → …)
//     into one Check Run rather than spawning N parallel rows.
//   - (status, conclusion) follows the phase-derived mapping
//     (WriteCheck handles this), identical to production.
//   - Optional previewURL is appended to the summary as a
//     Markdown link so the PR author can click through.
//
// We hand-roll the request (rather than reuse WriteCheck)
// because WriteCheck hard-codes the production name
// ("faas / build"); threading a name parameter through would
// leak the preview-only concept into the production code path.
func (c *ChecksAPI) WritePreviewCheck(ctx context.Context, repoFullName, commitSHA string, phase githubdgrpc.CheckPhase, previewURL, summary string) error {
	if repoFullName == "" || commitSHA == "" {
		return fmt.Errorf("githubd: repo and sha required for preview check-run")
	}
	fullSummary := summary
	if previewURL != "" {
		// Markdown link shape — GitHub's Check Run summary
		// field is plain text but renders URLs as links when
		// wrapped in Markdown link syntax. Keep the URL
		// outside the link text so a long hostname doesn't
		// blow up the PR UI's summary panel width.
		fullSummary = summary + "\n\nPreview URL: <" + previewURL + ">"
	}
	return c.writeCheckRun(ctx, repoFullName, commitSHA, previewCheckName, checkRunRequest{
		Name:       previewCheckName,
		HeadSHA:    commitSHA,
		Status:     phaseToStatus(phase),
		Conclusion: phaseToConclusion(phase),
		Output: &checkRunOutput{
			Title:   previewPhaseTitle(phase),
			Summary: fullSummary,
		},
		ExternalID: fmt.Sprintf("faas/%s/%s", repoFullName, commitSHA),
	})
}

// previewPhaseTitle maps a CheckPhase to a preview-specific
// title. Mirrors phaseTitle but uses preview-friendly copy so
// the PR UI distinguishes the "Preview queued / building / live"
// lifecycle from the production push pipeline.
func previewPhaseTitle(p githubdgrpc.CheckPhase) string {
	switch p {
	case githubdgrpc.CheckPhaseQueued:
		return "Preview queued"
	case githubdgrpc.CheckPhaseBuilding:
		return "Preview building"
	case githubdgrpc.CheckPhaseLive:
		return "Preview live"
	case githubdgrpc.CheckPhaseFailed:
		return "Preview failed"
	default:
		return "Preview"
	}
}

// WritePreviewCheckForkRefused posts the neutral Check Run
// that announces a fork-PR refusal (ADR-094 D3). It does NOT
// reuse WriteCheck directly because the (status, conclusion)
// pair is (completed, neutral) — the production phase-derived
// mapping only emits success/failure, never neutral. We
// hand-roll a single POST here so the check-run writer can
// stay generic.
//
// The shape mirrors the production WriteCheck HTTP call:
// same endpoint, same headers, same token resolver. The only
// difference is the request body.
//
// summary is the human-readable reason (e.g. "Fork PR
// refused — head repo differs from base repo").
func (c *ChecksAPI) WritePreviewCheckForkRefused(ctx context.Context, repoFullName, commitSHA, summary string) error {
	if repoFullName == "" || commitSHA == "" {
		return fmt.Errorf("githubd: repo and sha required for preview check-run")
	}
	return c.writeCheckRun(ctx, repoFullName, commitSHA, previewCheckName, checkRunRequest{
		Name:       previewCheckName,
		HeadSHA:    commitSHA,
		Status:     statusCompleted,
		Conclusion: previewCheckConclusionNeutral,
		Output: &checkRunOutput{
			Title:   "Preview skipped (security policy)",
			Summary: summary,
		},
		ExternalID: fmt.Sprintf("faas/%s/%s", repoFullName, commitSHA),
	})
}

// WriteCheck writes a check-run for (repo, sha, phase). When CheckRuns is
// configured, later phases PATCH the persisted run ID; test/legacy instances
// without that store retain the original create-per-call behavior.
func (c *ChecksAPI) WriteCheck(ctx context.Context, repoFullName, commitSHA string, phase githubdgrpc.CheckPhase, logsURL, summary string) error {
	if repoFullName == "" || commitSHA == "" {
		return fmt.Errorf("githubd: repo and sha required for check-run")
	}
	return c.writeCheckRun(ctx, repoFullName, commitSHA, prodCheckName, checkRunRequest{
		Name:       prodCheckName,
		HeadSHA:    commitSHA,
		Status:     phaseToStatus(phase),
		Conclusion: phaseToConclusion(phase),
		DetailsURL: logsURL,
		Output: &checkRunOutput{
			Title:   phaseTitle(phase),
			Summary: summary,
		},
		ExternalID: fmt.Sprintf("faas/%s/%s", repoFullName, commitSHA),
	})
}

// WriteSkippedCheckForInstallation posts a completed neutral production check
// when a commit explicitly opts out of deployment with [skip deploy] or
// [deploy skip]. The installation-scoped token keeps the acknowledgement
// least-privilege and matches the push dispatcher's binding resolution.
func (c *ChecksAPI) WriteSkippedCheckForInstallation(ctx context.Context, installationID int64, repoFullName, commitSHA, summary string) error {
	if repoFullName == "" || commitSHA == "" {
		return fmt.Errorf("githubd: repo and sha required for skipped check-run")
	}
	return c.writeCheckRunForInstallation(ctx, installationID, repoFullName, commitSHA, prodCheckName, checkRunRequest{
		Name:       prodCheckName,
		HeadSHA:    commitSHA,
		Status:     statusCompleted,
		Conclusion: previewCheckConclusionNeutral,
		Output: &checkRunOutput{
			Title:   "Deployment skipped",
			Summary: summary,
		},
		ExternalID: fmt.Sprintf("faas/%s/%s", repoFullName, commitSHA),
	})
}

// WriteAppCheck writes the independent lifecycle row for one workload in a
// monorepo. The exact installation ID comes from the authenticated webhook or
// durable deployment binding, avoiding an unscoped repo reverse lookup.
func (c *ChecksAPI) WriteAppCheck(ctx context.Context, installationID int64, repoFullName, commitSHA, appSlug string, phase githubdgrpc.CheckPhase, logsURL, summary string) error {
	return c.WriteScopedAppCheck(ctx, installationID, repoFullName, commitSHA, appSlug, "", phase, logsURL, summary)
}

// WriteScopedAppCheck writes a workload Check Run whose name and external ID
// include the deployment scope, preventing production and staging updates for
// the same commit from coalescing into one GitHub check.
func (c *ChecksAPI) WriteScopedAppCheck(ctx context.Context, installationID int64, repoFullName, commitSHA, appSlug, scope string, phase githubdgrpc.CheckPhase, logsURL, summary string) error {
	if repoFullName == "" || commitSHA == "" || appSlug == "" {
		return fmt.Errorf("githubd: repo, sha, and app slug required for app check-run")
	}
	checkName := "gregale / " + appSlug
	externalID := fmt.Sprintf("faas/%s/%s/%s", repoFullName, appSlug, commitSHA)
	if scope != "" {
		checkName += " / " + scope
		externalID = fmt.Sprintf("faas/%s/%s/%s/%s", repoFullName, appSlug, scope, commitSHA)
	}
	return c.writeCheckRunForInstallation(ctx, installationID, repoFullName, commitSHA, checkName, checkRunRequest{
		Name:       checkName,
		HeadSHA:    commitSHA,
		Status:     phaseToStatus(phase),
		Conclusion: phaseToConclusion(phase),
		DetailsURL: logsURL,
		Output: &checkRunOutput{
			Title:   phaseTitle(phase),
			Summary: summary,
		},
		ExternalID: externalID,
	})
}

func (c *ChecksAPI) WritePreviewCheckForInstallation(ctx context.Context, installationID int64, repoFullName, commitSHA string, phase githubdgrpc.CheckPhase, previewURL, summary string) error {
	return c.writePreviewCheck(ctx, installationID, repoFullName, commitSHA, phase, previewURL, summary, nil)
}

func (c *ChecksAPI) UpdatePreviewCheckWithFix(ctx context.Context, installationID int64, repoFullName, commitSHA string, phase githubdgrpc.CheckPhase, previewURL, summary string) (string, error) {
	var id int64
	if err := c.writePreviewCheck(ctx, installationID, repoFullName, commitSHA, phase, previewURL, summary, &id); err != nil {
		return "", err
	}
	link := url.URL{Scheme: "https", Host: "github.com", Path: "/" + repoFullName + "/runs/" + strconv.FormatInt(id, 10)}
	return link.String(), nil
}

func (c *ChecksAPI) writePreviewCheck(ctx context.Context, installationID int64, repoFullName, commitSHA string, phase githubdgrpc.CheckPhase, previewURL, summary string, acknowledgedID *int64) error {
	if repoFullName == "" || commitSHA == "" {
		return fmt.Errorf("githubd: repo and sha required for preview check-run")
	}
	if previewURL != "" {
		summary += "\n\nPreview URL: <" + previewURL + ">"
	}
	return c.writeCheckRunForInstallation(ctx, installationID, repoFullName, commitSHA, previewCheckName, checkRunRequest{
		acknowledgedID: acknowledgedID,
		Name:           previewCheckName,
		HeadSHA:        commitSHA,
		Status:         phaseToStatus(phase),
		Conclusion:     phaseToConclusion(phase),
		Output:         &checkRunOutput{Title: previewPhaseTitle(phase), Summary: summary},
		ExternalID:     fmt.Sprintf("faas/%s/%s", repoFullName, commitSHA),
	})
}

// WritePreviewCheckNeutralForInstallation completes the gregale-preview check
// of a commit no open PR previews any more (closed, superseded or torn down
// before its build finished), so it does not stay pending forever.
func (c *ChecksAPI) WritePreviewCheckNeutralForInstallation(ctx context.Context, installationID int64, repoFullName, commitSHA, title, summary string) error {
	if repoFullName == "" || commitSHA == "" {
		return fmt.Errorf("githubd: repo and sha required for preview check-run")
	}
	return c.writeCheckRunForInstallation(ctx, installationID, repoFullName, commitSHA, previewCheckName, checkRunRequest{
		Name:       previewCheckName,
		HeadSHA:    commitSHA,
		Status:     statusCompleted,
		Conclusion: previewCheckConclusionNeutral,
		Output:     &checkRunOutput{Title: title, Summary: summary},
		ExternalID: fmt.Sprintf("faas/%s/%s", repoFullName, commitSHA),
	})
}

func (c *ChecksAPI) WritePreviewCheckForkRefusedForInstallation(ctx context.Context, installationID int64, repoFullName, commitSHA, summary string) error {
	if repoFullName == "" || commitSHA == "" {
		return fmt.Errorf("githubd: repo and sha required for preview check-run")
	}
	return c.writeCheckRunForInstallation(ctx, installationID, repoFullName, commitSHA, previewCheckName, checkRunRequest{
		Name:       previewCheckName,
		HeadSHA:    commitSHA,
		Status:     statusCompleted,
		Conclusion: previewCheckConclusionNeutral,
		Output:     &checkRunOutput{Title: "Preview skipped (security policy)", Summary: summary},
		ExternalID: fmt.Sprintf("faas/%s/%s", repoFullName, commitSHA),
	})
}

// tokensForRepo resolves the installation token for the repo's
// installation. This used to hardcode installation_id=1 (every
// account shared the same install); review finding #1+#2 forces
// the reverse-lookup via BindingsLookup so each repo gets its own
// install token (or we fail closed with an explicit error rather
// than sending the request as the wrong account).
//
// Returns an error when the BindingsLookup is unset, when no app
// is bound to the repo, or when the per-install token exchange
// fails. We deliberately do NOT fall back to installation_id=1:
// §11 least-privilege forbids one customer's check-run from
// shipping under another customer's installation.
func (c *ChecksAPI) tokensForRepo(ctx context.Context, repoFullName string) (string, error) {
	if c.Tokens == nil {
		return "", fmt.Errorf("githubd: token cache not configured (slice 8)")
	}
	if c.Bindings == nil {
		return "", fmt.Errorf("githubd: bindings lookup not configured (review finding #1+#2)")
	}
	installID, err := c.Bindings.InstallationIDForRepo(ctx, repoFullName)
	if err != nil {
		if errors.Is(err, ErrNoBinding) {
			return "", fmt.Errorf("githubd: no app bound to repo %q (push dropped): %w", repoFullName, err)
		}
		return "", fmt.Errorf("githubd: lookup install id for repo %q: %w", repoFullName, err)
	}
	tok, err := c.Tokens.Token(ctx, installID)
	if err != nil {
		return "", fmt.Errorf("githubd: get install token (install=%d): %w", installID, err)
	}
	return tok, nil
}

const (
	statusQueued     = "queued"
	statusInProgress = "in_progress"
	statusCompleted  = "completed"
)

func phaseToStatus(p githubdgrpc.CheckPhase) string {
	switch p {
	case githubdgrpc.CheckPhaseQueued:
		return statusQueued
	case githubdgrpc.CheckPhaseBuilding:
		return statusInProgress
	case githubdgrpc.CheckPhaseLive:
		return statusCompleted
	case githubdgrpc.CheckPhaseFailed:
		return statusCompleted
	default:
		return statusQueued
	}
}

func phaseToConclusion(p githubdgrpc.CheckPhase) string {
	switch p {
	case githubdgrpc.CheckPhaseLive:
		return "success"
	case githubdgrpc.CheckPhaseFailed:
		return "failure"
	default:
		return ""
	}
}

func phaseTitle(p githubdgrpc.CheckPhase) string {
	switch p {
	case githubdgrpc.CheckPhaseQueued:
		return "Build queued"
	case githubdgrpc.CheckPhaseBuilding:
		return "Build in progress"
	case githubdgrpc.CheckPhaseLive:
		return "Deployment live"
	case githubdgrpc.CheckPhaseFailed:
		return "Deployment failed"
	default:
		return "faas build"
	}
}

// _ pins time so a future refactor that drops the import on
// unused-token usage doesn't drop it prematurely.
var _ = time.Time{}

// WritePreviewDestroyComment posts a one-time comment on the PR
// thread the preview was opened against (issue #961 Mega-C PR-1,
// leaf 3). The comment carries a Markdown link to the
// dashboard's one-click destroy action so the PR author (or any
// maintainer with repo access) can tear down the preview without
// having to navigate to the dashboard by hand.
//
// Dedupe is the caller's responsibility — pass a Store seam and
// stamp preview_destroy_commented_at BEFORE posting (mirrors the
// existing previewCheckOnce pattern). Re-posts within a single
// PR's lifetime are silent no-ops; the only reason to re-post is
// a PR close+reopen cycle, and that's intentional — the
// author/maintainer has asked for a fresh state.
//
// Same auth shape as WritePreviewCheck (Tokens + Bindings),
// distinct endpoint: POST /repos/{owner}/{repo}/issues/{n}/comments
// (the issue-comment surface, not the check-run surface).
//
// body is the Markdown body; caller composes it with the
// dashboard URL prefix.
func (c *ChecksAPI) WritePreviewDestroyComment(ctx context.Context, repoFullName string, prNumber int, body string) error {
	if repoFullName == "" || prNumber <= 0 {
		return fmt.Errorf("githubd: repo and pr_number required for preview destroy comment")
	}
	tokens, err := c.tokensForRepo(ctx, repoFullName)
	if err != nil {
		return err
	}
	payload, err := json.Marshal(struct {
		Body string `json:"body"`
	}{Body: body})
	if err != nil {
		return fmt.Errorf("githubd: marshal preview destroy comment: %w", err)
	}
	endpoint := fmt.Sprintf("%s/repos/%s/issues/%d/comments", GitHubAPI, repoFullName, prNumber)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+tokens)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "faas-githubd/1.0")
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("githubd: write preview destroy comment: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		return fmt.Errorf("githubd: write preview destroy comment: status=%d body=%s",
			resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return nil
}

// previewIssueComment is the small response shape needed by the issue
// comments API. Pull requests use the issue-comment endpoint in GitHub, so
// this works for PR threads without requiring a second API surface.
type previewIssueComment struct {
	ID   int64  `json:"id"`
	Body string `json:"body"`
	User struct {
		Type string `json:"type"`
	} `json:"user"`
	PerformedViaGitHubApp *struct {
		ID int64 `json:"id"`
	} `json:"performed_via_github_app"`
}

// previewCommentPageSize and previewCommentMaxPages bound the scan for the
// existing status comment: a thread longer than this gets a fresh comment.
const (
	previewCommentPageSize = 100
	previewCommentMaxPages = 10
)

// ownPreviewComment reports whether comment is this App's status comment.
// The marker alone is not proof: any commenter can paste it, and the
// installation token could then rewrite their comment. Only a bot comment
// qualifies, and with the App ID configured, one GitHub attributes to it.
func (c *ChecksAPI) ownPreviewComment(comment previewIssueComment, marker string) bool {
	if comment.ID == 0 || comment.User.Type != "Bot" || !strings.Contains(comment.Body, marker) {
		return false
	}
	return attributedToApp(c.AppID, comment.PerformedViaGitHubApp)
}

// attributedToApp reports whether a bot comment may be this App's. GitHub
// attributes a comment made with an App's installation token to that App;
// another App's attribution, including github-actions for a workflow's
// GITHUB_TOKEN, rules it out. A comment GitHub attributes to no App stays
// adoptable so an existing status comment is not duplicated.
func attributedToApp(appID int64, performedVia *struct {
	ID int64 `json:"id"`
}) bool {
	return appID == 0 || performedVia == nil || performedVia.ID == appID
}

// UpsertPreviewComment keeps one customer-facing preview status comment per
// PR. marker must be stable for the preview (for example,
// "<!-- gregale-preview:pr-42-demo-app -->"). The marker is intentionally
// hidden so a retry can find and PATCH the existing comment instead of
// spamming the thread with another bot message.
func (c *ChecksAPI) UpsertPreviewComment(ctx context.Context, installationID int64, repoFullName string, prNumber int, marker, body string) error {
	return c.writePreviewStatusComment(ctx, installationID, repoFullName, prNumber, marker, body, true)
}

// UpdatePreviewComment rewrites the preview status comment only when the
// PR already has one. A teardown reports through it: a workload that never
// had a comment of its own (a dependency preview) must not post one.
func (c *ChecksAPI) UpdatePreviewComment(ctx context.Context, installationID int64, repoFullName string, prNumber int, marker, body string) error {
	return c.writePreviewStatusComment(ctx, installationID, repoFullName, prNumber, marker, body, false)
}

func (c *ChecksAPI) writePreviewStatusComment(ctx context.Context, installationID int64, repoFullName string, prNumber int, marker, body string, create bool) error {
	if installationID <= 0 || repoFullName == "" || prNumber <= 0 || marker == "" || body == "" {
		return fmt.Errorf("githubd: installation, repo, pr_number, marker, and body are required for preview comment")
	}
	if !strings.Contains(body, marker) {
		body = marker + "\n" + body
	}
	token, err := c.installationToken(ctx, installationID)
	if err != nil {
		return err
	}
	for page := 1; page <= previewCommentMaxPages; page++ {
		comments, err := c.listPreviewComments(ctx, token, repoFullName, prNumber, page)
		if err != nil {
			return err
		}
		for _, comment := range comments {
			if !c.ownPreviewComment(comment, marker) {
				continue
			}
			return c.writePreviewComment(ctx, token, http.MethodPatch,
				fmt.Sprintf("%s/repos/%s/issues/comments/%d", GitHubAPI, repoFullName, comment.ID), body, http.StatusOK)
		}
		if len(comments) < previewCommentPageSize {
			break
		}
	}
	if !create {
		return nil
	}
	return c.writePreviewComment(ctx, token, http.MethodPost,
		fmt.Sprintf("%s/repos/%s/issues/%d/comments", GitHubAPI, repoFullName, prNumber), body, http.StatusCreated)
}

func (c *ChecksAPI) installationToken(ctx context.Context, installationID int64) (string, error) {
	if c.Tokens == nil || installationID <= 0 {
		return "", fmt.Errorf("githubd: installation-scoped GitHub token is not configured")
	}
	token, err := c.Tokens.Token(ctx, installationID)
	if err != nil {
		return "", fmt.Errorf("githubd: get install token (install=%d): %w", installationID, err)
	}
	return token, nil
}

func (c *ChecksAPI) listPreviewComments(ctx context.Context, token, repoFullName string, prNumber, page int) ([]previewIssueComment, error) {
	endpoint := fmt.Sprintf("%s/repos/%s/issues/%d/comments?per_page=%d&page=%d", GitHubAPI, repoFullName, prNumber, previewCommentPageSize, page)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	setGitHubHeaders(req, token)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("githubd: list preview comments: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		return nil, fmt.Errorf("githubd: list preview comments: status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	var comments []previewIssueComment
	if err := decodeGitHubJSON(resp.Body, &comments); err != nil {
		return nil, fmt.Errorf("githubd: decode preview comments: %w", err)
	}
	return comments, nil
}

func (c *ChecksAPI) writePreviewComment(ctx context.Context, token, method, endpoint, body string, wantStatus int) error {
	payload, err := json.Marshal(struct {
		Body string `json:"body"`
	}{Body: body})
	if err != nil {
		return fmt.Errorf("githubd: marshal preview comment: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	setGitHubHeaders(req, token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("githubd: write preview comment: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != wantStatus {
		respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		return fmt.Errorf("githubd: write preview comment: status=%d body=%s", resp.StatusCode, strings.TrimSpace(string(respBody)))
	}
	return nil
}

func setGitHubHeaders(req *http.Request, token string) {
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "faas-githubd/1.0")
}

// WriteCheckCoalesced is the rate-limit defensive wrapper around
// ChecksAPI.WriteCheck (PR-D / ADR-012 §6 closure). GitHub's
// Checks API caps each install at 1000 calls/hour (100 req/min
// burst); without coalescing, a noisy push loop could trip the
// cap and starve the operator's other PRs of check-runs.
//
// Coalescing rule: per (repo, sha), only POST when the incoming
// phase differs from the last-reported phase. The wrapper holds
// the last phase in an in-memory map keyed by (repo, sha) with
// a janitor that evicts entries older than 1h. The map is
// process-local (a daemon restart resets the state, which is
// safe — the worst case is one extra POST per active (repo,
// sha) at restart, not a rate-limit trip).
//
// Phase transitions that are valid:
//
//	Unspecified → Queued    (first call after enqueue)
//	Queued      → Building  (build started)
//	Building    → Live      (deploy succeeded)
//	Building    → Failed    (deploy failed)
//
// Same-phase re-posts (e.g. retry storms, idempotency replays)
// are silently dropped and the
// `githubd_checks_call_total{status="skipped_coalesced"}` counter
// is incremented so the on-call can see the dedup rate.
//
// Failure semantics: when the underlying WriteCheck returns an
// error, the cache entry is NOT updated so the next call retries
// the same phase. The Prometheus counter
// `githubd_checks_call_total{status="http_error"}` is bumped on
// each error.
var (
	checksCoalesceMu      sync.Mutex
	checksCoalesceCache   = map[string]checksCoalesceEntry{}
	checksCoalesceMinAge  = 1 * time.Hour
	checksCoalesceJanitor = 1 * time.Minute
)

// checksCoalesceEntry tracks the last-reported phase per (repo,
// sha) plus the wall-clock instant of the last successful POST.
// The cachedAt timestamp is what the janitor keys on to evict
// stale entries — without it, the map grows unboundedly across
// hot repos (a single GitHub App install can have thousands of
// active (repo, sha) tuples over its lifetime).
type checksCoalesceEntry struct {
	phase    githubdgrpc.CheckPhase
	cachedAt time.Time
}

// WriteCheckCoalesced wraps ChecksAPI.WriteCheck with per-(repo, sha)
// phase coalescing. Returns nil on a same-phase replay; otherwise
// delegates and caches the new phase on success.
func WriteCheckCoalesced(ctx context.Context, c ChecksWriter, repoFullName, commitSHA string, phase githubdgrpc.CheckPhase, logsURL, summary string) error {
	if c == nil {
		return nil
	}
	key := repoFullName + "@" + commitSHA + "@" + githubscope.Account(ctx)
	checksCoalesceMu.Lock()
	last, seen := checksCoalesceCache[key]
	checksCoalesceMu.Unlock()
	if seen && last.phase == phase {
		checksCallCounter.WithLabelValues("skipped_coalesced").Inc()
		return nil
	}
	err := c.WriteCheck(ctx, repoFullName, commitSHA, phase, logsURL, summary)
	if err != nil {
		checksCallCounter.WithLabelValues("http_error").Inc()
		return err
	}
	checksCoalesceMu.Lock()
	checksCoalesceCache[key] = checksCoalesceEntry{phase: phase, cachedAt: time.Now()}
	checksCoalesceMu.Unlock()
	checksCallCounter.WithLabelValues("posted").Inc()
	return nil
}

// checksCoalesceJanitorLoop evicts entries older than
// checksCoalesceMinAge. Without a janitor the map grows
// unboundedly across a daemon's lifetime (test finding #4).
// The loop runs forever; the daemon is the only process that owns
// the package, so the goroutine exits with the process.
func checksCoalesceJanitorLoop() {
	t := time.NewTicker(checksCoalesceJanitor)
	defer t.Stop()
	for range t.C {
		cutoff := time.Now().Add(-checksCoalesceMinAge)
		checksCoalesceMu.Lock()
		for k, v := range checksCoalesceCache {
			if v.cachedAt.Before(cutoff) {
				delete(checksCoalesceCache, k)
			}
		}
		checksCoalesceMu.Unlock()
	}
}

// checksCallCounter is the Prometheus counter exposed by
// WriteCheckCoalesced. Defined as a package-level var so a test
// can swap it for a recording fake without rewiring the
// production wiring. Registration is wrapped in sync.Once so a
// second package init (e.g. when cmd/githubd imports pkg/githubd
// twice for whitebox tests) is a no-op rather than a panic.
var checksCallCounter = prometheus.NewCounterVec(prometheus.CounterOpts{
	Name: "githubd_checks_call_total",
	Help: "Outcome of each WriteCheck call after the coalescing wrapper. status=posted|skipped_coalesced|http_error.",
}, []string{"status"})

var checksCallCounterOnce sync.Once

func init() {
	checksCallCounterOnce.Do(func() {
		prometheus.MustRegister(checksCallCounter)
	})
	go checksCoalesceJanitorLoop()
}
