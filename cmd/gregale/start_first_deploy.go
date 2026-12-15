package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

const firstDeployReviewTTL = 15 * time.Minute

// Only the reviewed source fingerprint and remote identities go on disk.
type firstDeployRun struct {
	ID              string    `json:"run_id"`
	AccountID       string    `json:"account_id"`
	API             string    `json:"api_base"`
	Source          string    `json:"source"`
	Digest          string    `json:"source_digest"`
	App             string    `json:"app"`
	AppID           string    `json:"app_id,omitempty"`
	DeploymentID    string    `json:"deployment_id,omitempty"`
	DeploySessionID string    `json:"deploy_session_id,omitempty"`
	HealthPath      string    `json:"health_path,omitempty"`
	ExpiresAt       time.Time `json:"expires_at"`
}

type firstDeployResult struct {
	firstDeployRun
	Environment          string                              `json:"environment"`
	TrafficEffect        string                              `json:"traffic_effect"`
	Status               string                              `json:"status"`
	ConfigurationPending string                              `json:"configuration_pending,omitempty"`
	CronActivation       *api.DeploymentCronActivationStatus `json:"cron_activation,omitempty"`
	DeploymentStatus     string                              `json:"deployment_status,omitempty"`
	PreviewURL           string                              `json:"preview_url,omitempty"`
	Verification         *api.DeploymentResponseCheckResult  `json:"verification,omitempty"`
	VerificationPath     string                              `json:"verification_path,omitempty"`
	Verified             bool                                `json:"verified"`
	PublicAccessVerified bool                                `json:"public_access_verified"`
	NextCommand          string                              `json:"next_command,omitempty"`
}

func cmdFirstDeploy(args []string, name, id string, apply bool, checkPath string) int {
	previousJSON, previousNonInteractive := jsonOutput, nonInteractive
	jsonOutput, nonInteractive = true, true
	defer func() { jsonOutput, nonInteractive = previousJSON, previousNonInteractive }()
	if id == "" && (!api.ValidAppSlug(name) || api.IsReservedAppSlug(name) || apply || checkPath != "") ||
		id != "" && (!validDeploySessionID(id) || len(args) != 0 || name != "" || checkPath != "" && !api.ValidDeploymentResponseCheckPath(checkPath)) {
		return printErr("Invalid first deploy arguments", errors.New("review with start [path] --name APP, then use start --resume RUN_ID --yes [--check-path PATH]"))
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	account, err := client.Whoami(ctx)
	if err != nil {
		return printErr("Could not verify account", err)
	}
	if account.ID == "" {
		return printErr("Could not verify account", errors.New("API returned an account without an ID"))
	}
	stateHome, _, err := gregaleStateHome()
	if err != nil {
		return printErr("Could not locate first deploy state", err)
	}
	if id == "" {
		source := "."
		if len(args) != 0 {
			source = args[0]
		}
		run, err := reviewFirstDeploy(ctx, client, account, source, name)
		if err != nil {
			return printErr("Could not review first deploy", err)
		}
		if err := writePrivateDeployState(filepath.Join(stateHome, "gregale", "first-deploy", run.ID+".json"), run); err != nil {
			return printErr("Could not save first deploy review", err)
		}
		return jsonOut(writeJSON(run.result("review_required")))
	}
	statePath := filepath.Join(stateHome, "gregale", "first-deploy", id+".json")
	lock, err := lockDeploySession(statePath)
	if err != nil {
		return printErr("Could not lock first deploy", err)
	}
	defer func() { _ = lock.Close() }()
	data, err := os.ReadFile(statePath)
	if err != nil {
		return printErr("Could not read first deploy", err)
	}
	var run firstDeployRun
	if json.Unmarshal(data, &run) != nil || run.ID != id || !api.ValidAppSlug(run.App) ||
		run.AccountID != account.ID || run.API != client.BaseURL() || !filepath.IsAbs(run.Source) || run.Digest == "" || run.ExpiresAt.IsZero() {
		return printErr("Could not read first deploy", errors.New("saved run is invalid or belongs to another account or API endpoint"))
	}
	if run.DeploymentID == "" && run.AppID != "" {
		receipt, err := client.GetDeploymentSubmission(ctx, run.App, run.ID)
		if err != nil && !isNotFound(err) {
			return printErr("Could not recover first deploy acceptance", err)
		}
		if err == nil {
			if receipt.AttemptID != run.ID || receipt.AppID != run.AppID || !api.ValidDeploymentResponseCheckID(receipt.DeploymentID) || receipt.AcceptedAt.IsZero() {
				return printErr("Could not recover first deploy acceptance", errors.New("submission receipt does not match this run"))
			}
			deployment, err := client.GetDeployment(ctx, receipt.DeploymentID)
			if err != nil {
				return printErr("Could not read accepted deployment", err)
			}
			if !run.matchesDeployment(deployment, receipt.DeploymentID) {
				return printErr("Could not recover first deploy acceptance", errors.New("deployment identity does not match the first deploy run"))
			}
			run.DeploymentID = receipt.DeploymentID
			if err := writePrivateDeployState(statePath, run); err != nil {
				return printErr("Could not save accepted deployment", err)
			}
			return run.observeDeployment(ctx, client, deployment, checkPath)
		}
	}
	if run.DeploymentID == "" {
		if time.Now().After(run.ExpiresAt) {
			return printErr("First deploy review expired", errors.New("inspect this app's release history before reviewing a new run"))
		}
		if !apply {
			out := run.result("review_required")
			out.NextCommand = firstDeployResumeCommand(run.ID, checkPath, true)
			return jsonOut(writeJSON(out))
		}
		if code := run.submit(ctx, statePath, client, account, checkPath); code != 0 {
			return code
		}
	}
	return run.observe(ctx, client, checkPath)
}

func reviewFirstDeploy(ctx context.Context, client *Client, account api.AccountResponse, source, name string) (firstDeployRun, error) {
	source, err := canonicalStartScope(source)
	if err != nil {
		return firstDeployRun{}, err
	}
	if _, key, err := startSourceContext(source); err != nil || key != "" {
		return firstDeployRun{}, errors.New("first deploy automation requires an unlinked directory; use deploy for a linked project")
	}
	if detectShape(source) != shapeApp || projectWorkloadCount(source) >= 2 {
		return firstDeployRun{}, errors.New("first deploy automation requires one detected HTTP app")
	}
	if scope, err := manifestDeploymentScope(name, source); err != nil || scope != "" && scope != api.DefaultEnvScope {
		if err != nil {
			return firstDeployRun{}, err
		}
		return firstDeployRun{}, errors.New("first deploy automation requires the default deployment scope")
	}
	if _, err := client.GetApp(ctx, name); !isNotFound(err) {
		if err == nil {
			err = errors.New("the app already exists; choose a new slug or use deploy")
		}
		return firstDeployRun{}, err
	}
	runner := startRunner{ctx: ctx, client: client, account: account, target: &startTarget{}, session: startSession{AppSlug: name, SourcePath: source}}
	if err := runner.requireStartCompatibility(ctx, client); err != nil {
		return firstDeployRun{}, err
	}
	report := runDoctorChecksForShape(source, shapeApp)
	if err := runner.checkStartConfiguration(&report, nil); err != nil {
		return firstDeployRun{}, err
	}
	if report.HasErrors() {
		return firstDeployRun{}, errors.New("source preflight found blockers; run gregale doctor for this directory and review again")
	}
	snapshot, err := runner.snapshotSource(ctx)
	if err != nil {
		return firstDeployRun{}, err
	}
	run := firstDeployRun{ID: strings.ReplaceAll(uuid.NewString(), "-", ""), AccountID: account.ID, API: client.BaseURL(),
		Source: source, Digest: firstDeploySourceDigest(snapshot), App: name, ExpiresAt: time.Now().UTC().Add(firstDeployReviewTTL)}
	if report.Profile != nil && safeStartHealthPath(report.Profile.HealthPath) {
		run.HealthPath = report.Profile.HealthPath
	}
	return run, nil
}

func firstDeploySourceDigest(snapshot *startSourceSnapshot) string {
	paths := make([]string, 0, len(snapshot.files))
	for path := range snapshot.files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	digest := sha256.New()
	_, _ = fmt.Fprintf(digest, "%q\n", snapshot.root)
	for _, path := range paths {
		file := snapshot.files[path]
		_, _ = fmt.Fprintf(digest, "%q %o %x\n", path, file.mode, file.digest)
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func (r *firstDeployRun) submit(ctx context.Context, statePath string, client *Client, account api.AccountResponse, checkPath string) int {
	runner := startRunner{ctx: ctx, client: client, account: account, session: startSession{SourcePath: r.Source}}
	snapshot, err := runner.snapshotSource(ctx)
	if err != nil {
		return printErr("Could not recheck reviewed source", err)
	}
	if firstDeploySourceDigest(snapshot) != r.Digest {
		return printErr("Source changed after review", errors.New("review the updated source before deploying"))
	}
	runner.reviewedSource = snapshot
	if err := runner.requireStartCompatibility(ctx, client); err != nil {
		return printErr("Could not verify deploy compatibility", err)
	}
	key := "first-deploy-" + r.ID
	execution := deployExecution{
		attemptID:              r.ID,
		resumeCommand:          firstDeployResumeCommand(r.ID, checkPath, true),
		sourcePreflightChecked: true,
		onSessionSaved: func(id string) error {
			r.DeploySessionID = id
			return writePrivateDeployState(statePath, r)
		},
		resolveApp: func(ctx context.Context, client *Client, request api.CreateAppRequest) (api.AppResponse, error) {
			if client.BaseURL() != r.API || request.Slug != r.App {
				return api.AppResponse{}, errors.New("deployment target changed after review")
			}
			current, err := client.Whoami(ctx)
			if err != nil {
				return api.AppResponse{}, err
			}
			if current.ID != r.AccountID {
				return api.AppResponse{}, errors.New("account changed after review")
			}
			if _, link, err := startSourceContext(r.Source); err != nil || link != "" {
				return api.AppResponse{}, errors.New("source context changed after review")
			}
			if err := runner.verifyReviewedSource(ctx); err != nil {
				return api.AppResponse{}, err
			}
			if r.AppID != "" {
				app, err := client.GetApp(ctx, r.App)
				if err == nil && app.ID != r.AppID {
					err = errors.New("app identity changed after review")
				}
				return app, err
			}
			app, err := client.CreateApp(api.ContextWithIdempotencyKey(ctx, key), request)
			if err != nil {
				return app, err
			}
			if app.ID == "" || app.Slug != r.App {
				return app, errors.New("created app did not identify the reviewed target")
			}
			r.AppID = app.ID
			return app, writePrivateDeployState(statePath, r)
		},
		onReceipt: func(receipt *DeployReceipt) int {
			if !api.ValidDeploymentResponseCheckID(receipt.ID) || receipt.AppID != "" && receipt.AppID != r.AppID {
				return printErr("Could not save accepted deployment", errors.New("deployment receipt does not identify this launch"))
			}
			r.DeploymentID = receipt.ID
			if err := writePrivateDeployState(statePath, r); err != nil {
				return printErr("Could not save accepted deployment", err)
			}
			return 0
		},
	}
	return cmdDeployTarballToExisting(ctx, []string{"--path", r.Source, "--app", "--name", r.App, "--source=worktree", "--environment=", "--yes", "--no-wait", "--idempotency-key", key}, false, execution)
}

// cmdResumeFirstDeploySettings runs only the saved post-accept settings step.
// The hosted bridge supplies its private checkpoint directory and exact receipt
// selectors. It never submits a deployment or reapplies an expired upload.
func cmdResumeFirstDeploySettings(ctx context.Context, app, attemptID, deploymentID string) int {
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	receipt, err := client.GetDeploymentSubmission(ctx, app, attemptID)
	if err != nil {
		return printErr("Could not read the accepted first deployment", err)
	}
	if receipt.AttemptID != attemptID || !api.ValidDeploymentResponseCheckID(receipt.AppID) ||
		!sameUUID(receipt.DeploymentID, deploymentID) || receipt.AcceptedAt.IsZero() {
		return printErr("Invalid first-deploy settings recovery", errors.New("submission receipt does not match the selected deployment"))
	}
	d, err := client.GetDeployment(ctx, receipt.DeploymentID)
	if err != nil {
		return printErr("Could not read the accepted first deployment", err)
	}
	if !sameUUID(d.ID, receipt.DeploymentID) || d.AppID != receipt.AppID ||
		scopeOrDefault(d.Scope) != api.DefaultEnvScope || d.Status != statusLive || !isCompletedDeployment(d) {
		return printErr("First deployment is no longer ready for settings recovery", errors.New("use the live deployment from the original first-deploy attempt"))
	}
	run := firstDeployRun{ID: attemptID, App: app, AppID: receipt.AppID}
	if err := run.resumeSettings(ctx, client, receipt); err != nil {
		return printErr("Saved first deploy settings remain pending", err)
	}
	return jsonOut(writeJSON(receipt))
}

func (r firstDeployRun) resumeSettings(ctx context.Context, c *Client, receipt api.DeploymentSubmissionReceipt) error {
	return r.withDeploySession(c, receipt.DeploymentID, func(s *savedDeploySession) error {
		return s.applyFirstDeploySettings(ctx, c, receipt)
	})
}

func (s *savedDeploySession) applyFirstDeploySettings(ctx context.Context, c *Client, receipt api.DeploymentSubmissionReceipt) error {
	if s.record.DeploymentID == "" {
		if err := s.rememberSubmissionReceipt(receipt); err != nil {
			return err
		}
	}
	return s.applySettings(ctx, c)
}

func (r firstDeployRun) withDeploySession(c *Client, deploymentID string, use func(*savedDeploySession) error) error {
	if r.DeploySessionID != "" && !validDeploySessionID(r.DeploySessionID) {
		return errors.New("saved first deploy has an invalid deploy session ID")
	}
	dir, err := deploySessionDir(c)
	if err != nil {
		return err
	}
	selected, err := r.findDeploySession(dir, deploymentID)
	if err != nil {
		return err
	}
	// A CLI run is authenticated by its saved account and API endpoint.
	// After credential renewal, its original journal may be in another
	// connection directory. Hosted recovery stays within its connection.
	if (selected == nil || selected.record.DeploymentID == "") && r.AccountID != "" && r.API == c.BaseURL() {
		dirs, err := os.ReadDir(filepath.Dir(dir))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		for _, entry := range dirs {
			if !entry.IsDir() || len(entry.Name()) != sha256.Size*2 || entry.Name() == filepath.Base(dir) {
				continue
			}
			if _, err := hex.DecodeString(entry.Name()); err != nil {
				continue
			}
			candidate, err := r.findDeploySession(filepath.Join(filepath.Dir(dir), entry.Name()), deploymentID)
			if err != nil {
				return err
			}
			if candidate != nil && preferFirstDeploySession(candidate, selected) {
				selected = candidate
			}
		}
	}
	if selected == nil {
		return errors.New("the settings checkpoint for this first deploy is unavailable")
	}
	lock, err := lockDeploySession(selected.path)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	s, err := loadDeploySessionForConnection(selected.record.Connection, selected.path)
	if err != nil {
		return err
	}
	if !r.matchesSession(s.record, deploymentID) {
		return errors.New("saved settings belong to a different deployment attempt")
	}
	return use(s)
}

func (r firstDeployRun) findDeploySession(dir, deploymentID string) (*savedDeploySession, error) {
	if r.DeploySessionID != "" {
		path := filepath.Join(dir, r.DeploySessionID+".json")
		s, err := loadDeploySessionForConnection(filepath.Base(dir), path)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if !r.matchesSession(s.record, deploymentID) {
			return nil, errors.New("saved settings belong to a different deployment attempt")
		}
		return s, nil
	}
	// Earlier runs did not link the deploy-session ID in the first-deploy
	// record. Find the journal by its native attempt and exact identities.
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var selected *savedDeploySession
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), ".json") || !file.Type().IsRegular() {
			continue
		}
		s, err := loadDeploySessionForConnection(filepath.Base(dir), filepath.Join(dir, file.Name()))
		if err == nil && r.matchesSession(s.record, deploymentID) && preferFirstDeploySession(s, selected) {
			selected = s
		}
	}
	return selected, nil
}

func preferFirstDeploySession(candidate, selected *savedDeploySession) bool {
	if selected == nil {
		return true
	}
	if (candidate.record.DeploymentID != "") != (selected.record.DeploymentID != "") {
		return candidate.record.DeploymentID != ""
	}
	return candidate.record.CreatedAt.After(selected.record.CreatedAt)
}

func (r firstDeployRun) matchesDeployment(d api.DeploymentResponse, deploymentID string) bool {
	return sameUUID(d.ID, deploymentID) && d.AppID == r.AppID && scopeOrDefault(d.Scope) == api.DefaultEnvScope
}

func (r firstDeployRun) matchesSession(record deploySessionRecord, deploymentID string) bool {
	return record.Project == nil && record.AppSlug == r.App && record.AppID == r.AppID && record.AttemptID == r.ID &&
		record.Outcome != deploySubmissionRejected && (record.DeploymentID == "" || sameUUID(record.DeploymentID, deploymentID))
}

func firstDeployResumeCommand(id, checkPath string, apply bool) string {
	command := recoveryCLI() + " --non-interactive --json start --resume " + id
	if apply {
		command += " --yes"
	}
	if checkPath != "" {
		command += " --check-path " + recoveryArgument(checkPath)
	}
	return command
}

func (r firstDeployRun) result(status string) firstDeployResult {
	out := firstDeployResult{firstDeployRun: r, Environment: api.DefaultEnvScope, Status: status,
		TrafficEffect: "Create this app and serve its first release."}
	switch status {
	case "review_required", "pending", "response_failed", "configuration_pending":
		out.NextCommand = firstDeployResumeCommand(r.ID, "", status == "review_required")
	case "deployment_failed", "configuration_failed":
		out.NextCommand = recoveryCLI() + " release get " + recoveryArgument(r.DeploymentID) + " --app " + recoveryArgument(r.App)
	}
	return out
}

func (r firstDeployRun) observe(ctx context.Context, client *Client, checkPath string) int {
	dep, err := client.GetDeployment(ctx, r.DeploymentID)
	if err != nil {
		return printErr("Could not read accepted deployment", err)
	}
	if !r.matchesDeployment(dep, r.DeploymentID) {
		return printErr("Could not read accepted deployment", errors.New("deployment identity does not match the first deploy run"))
	}
	return r.observeDeployment(ctx, client, dep, checkPath)
}

func (r firstDeployRun) observeDeployment(ctx context.Context, client *Client, dep api.DeploymentResponse, checkPath string) int {
	out := r.result("pending")
	out.DeploymentStatus = dep.Status
	if !isCompletedDeployment(dep) {
		if checkPath != "" {
			out.NextCommand += " --check-path " + recoveryArgument(checkPath)
		}
		return jsonOut(writeJSON(out))
	}
	if dep.Status != statusLive {
		out = r.result("deployment_failed")
		out.DeploymentStatus = dep.Status
		if code := jsonOut(writeJSON(out)); code != 0 {
			return code
		}
		return 1
	}
	if cron := dep.Configuration.IncompleteCronActivation(); cron != nil {
		return r.reportCronActivation(dep, cron, checkPath)
	}
	var postgresChangesPending bool
	if err := r.withDeploySession(client, dep.ID, func(session *savedDeploySession) error {
		if session.record.DeploymentID == "" {
			receipt, err := client.GetDeploymentSubmission(ctx, r.App, r.ID)
			if err != nil {
				return err
			}
			if !sameUUID(receipt.DeploymentID, dep.ID) {
				return errors.New("submission receipt identifies a different deployment")
			}
			if err := session.rememberSubmissionReceipt(receipt); err != nil {
				return err
			}
		}
		if err := session.applySettings(ctx, client); err != nil {
			return err
		}
		if err := session.applyActivatedPostgresChanges(ctx, client, dep); err != nil {
			return err
		}
		postgresChangesPending = session.record.PostgresChanges.pending()
		return nil
	}); err != nil {
		return printErr("Could not finish saved first deploy configuration; resume the same run", err)
	}
	if postgresChangesPending {
		out = r.result("configuration_pending")
		out.ConfigurationPending = "postgres_changes"
		out.DeploymentStatus = dep.Status
		if checkPath != "" {
			out.NextCommand += " --check-path " + recoveryArgument(checkPath)
		}
		return jsonOut(writeJSON(out))
	}
	if checkPath == "" {
		runner := startRunner{session: startSession{HealthPath: r.HealthPath}}
		runner.captureDeployment(dep)
		checkPath = runner.suggestedRequestPath()
	}
	request := api.DeploymentResponseCheckRequest{AppID: r.AppID, Scope: api.DefaultEnvScope, Path: checkPath}
	result, err := deploymentResponseCheck(ctx, client, r.App, dep.ID, request)
	if err != nil {
		return printErr("Could not verify accepted deployment; resume the same run to check again", err)
	}
	out = r.result("verified")
	out.DeploymentStatus, out.Verification = dep.Status, &result
	out.VerificationPath = checkPath
	out.Verified = result.HTTPStatus >= 200 && result.HTTPStatus < 300
	if preview, err := client.GetDeploymentURL(ctx, dep.ID); err == nil && preview.Alive && sameUUID(preview.DeploymentID, dep.ID) && preview.AppID == dep.AppID {
		out.PreviewURL = preview.URL
	}
	if !out.Verified {
		out.Status, out.NextCommand = "response_failed", r.result("response_failed").NextCommand+" --check-path "+recoveryArgument(checkPath)
		if code := jsonOut(writeJSON(out)); code != 0 {
			return code
		}
		return 1
	}
	return jsonOut(writeJSON(out))
}

func (r firstDeployRun) reportCronActivation(dep api.DeploymentResponse, cron *api.DeploymentCronActivationStatus, checkPath string) int {
	out := r.result("configuration_failed")
	out.DeploymentStatus, out.CronActivation = dep.Status, cron
	if cron.Status != "pending" {
		if code := jsonOut(writeJSON(out)); code != 0 {
			return code
		}
		return 1
	}
	out.Status, out.ConfigurationPending = "configuration_pending", "crons"
	out.NextCommand = firstDeployResumeCommand(r.ID, checkPath, false)
	return jsonOut(writeJSON(out))
}
