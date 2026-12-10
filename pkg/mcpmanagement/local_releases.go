package mcpmanagement

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
)

// LocalCLI runs the serving gregale binary itself with --non-interactive
// --json, this connection's credential and API base, and args
// (ADR-20261026141841). It returns the finished command; err reports only a
// command that could not run or was cancelled.
type LocalCLI func(ctx context.Context, args []string, stdin []byte) (LocalCLIResult, error)

// LocalCLIResult is one finished command. Runners bound both streams.
type LocalCLIResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
}

// Local tool bounds, not platform quotas (those live in pkg/api/limits.go).
const (
	localDeployTimeout  = 10 * time.Minute
	maxLocalSourceFiles = 200_000
	maxLocalShapeBytes  = 32 << 10
	maxEnvChangeKeys    = 50
)

var envKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)

type localSourcePlan struct {
	Uploaded    bool            `json:"uploaded,omitempty"`
	Path        string          `json:"path"`
	Fingerprint string          `json:"fingerprint"`
	Files       int             `json:"files"`
	Bytes       int64           `json:"bytes"`
	NewApp      bool            `json:"new_app"`
	CreateOnly  bool            `json:"create_only,omitempty"`
	Shape       json.RawMessage `json:"shape,omitempty"`
}

type envChangePlan struct {
	Keys             []string        `json:"keys"`
	Changes          json.RawMessage `json:"changes"`
	ApplyMode        string          `json:"apply_mode"`
	Restart          bool            `json:"restart,omitempty"`
	ExpectedRevision int64           `json:"expected_revision"`
}

type planLocalDeployArgs struct {
	uploaded    bool
	firstDeploy bool
	Path        string `json:"path" jsonschema:"Absolute project directory"`
	App         string `json:"app" jsonschema:"App slug; created on apply if missing"`
	Reason      string `json:"reason" jsonschema:"Reviewable release reason; at most 280 characters"`
	CreateOnly  bool   `json:"create_only,omitempty" jsonschema:"Create the app without deploying"`
}

type planEnvChangeArgs struct {
	App         string            `json:"app" jsonschema:"Existing Gregale app slug"`
	Project     string            `json:"project,omitempty" jsonschema:"Project slug for a named environment"`
	Environment string            `json:"environment,omitempty" jsonschema:"Named environment; omit for default"`
	Values      map[string]string `json:"values" jsonschema:"1 to 50 KEY: value pairs; keys match ^[A-Za-z][A-Za-z0-9_]*$, values hold no newlines"`
	Reason      string            `json:"reason" jsonschema:"Reviewable change reason; at most 280 characters"`
	Restart     bool              `json:"restart,omitempty" jsonschema:"Restart so values apply now; otherwise on the next cold wake"`
}

func registerLocalReleases(s *mcp.Server, m *management) {
	// Remote grants consent to existing app identities, and the bridge host's
	// files and credentials are not the caller's: local connections only.
	if m.opts.LocalCLI == nil || m.opts.AllowedApps != nil || m.remote() {
		return
	}
	register(s, m, "gregale_plan_local_deploy", "Review a local single-app directory. Pins source and release state for 15 minutes. Apply stages a serving app at 0% for promotion.", m.planLocalDeploy)
	if !m.opts.AllowWrites {
		return
	}
	registerTool(s, m, "gregale_apply_local_deploy", "Upload the reviewed directory and create the app if planned. May incur costs. Retry the same plan ID and follow gregale_wait_deployment.", false, m.applyLocalDeploy)
}

func (m *management) planLocalDeploy(ctx context.Context, args planLocalDeployArgs) (any, error) {
	if err := validateReason(args.App, args.Reason); err != nil {
		return nil, err
	}
	if !api.ValidAppSlug(args.App) {
		return nil, invalid("invalid_argument", "app must be a valid Gregale app slug")
	}
	dir, err := localProjectDir(args.Path, args.App)
	if err != nil {
		return nil, err
	}
	return m.planDirDeploy(ctx, dir, args)
}

// directoryDeployTarget is the caller's observed deploy target. Hosted
// planning resolves it before taking ownership of a single-use archive.
type directoryDeployTarget struct {
	account api.AccountResponse
	app     api.AppResponse
	newApp  bool
}

func (m *management) preflightDirectoryDeploy(ctx context.Context, args planLocalDeployArgs) (directoryDeployTarget, error) {
	account, err := m.client.Whoami(ctx)
	if err != nil {
		return directoryDeployTarget{}, err
	}
	app, lookupErr := m.client.GetApp(ctx, args.App)
	missing := notFound(lookupErr)
	if lookupErr != nil && !missing {
		return directoryDeployTarget{}, lookupErr
	}
	if missing && !args.CreateOnly {
		if err := firstDeployCapacity(account); err != nil {
			return directoryDeployTarget{}, err
		}
	}
	return directoryDeployTarget{account: account, app: app, newApp: missing}, nil
}

// planDirDeploy plans a local directory after resolving the caller's target.
func (m *management) planDirDeploy(ctx context.Context, dir string, args planLocalDeployArgs) (any, error) {
	target, err := m.preflightDirectoryDeploy(ctx, args)
	if err != nil {
		return nil, err
	}
	return m.planDirDeployWithTarget(ctx, dir, args, target)
}

// planDirDeployWithTarget plans a local directory or the hosted bridge's
// sanitized copy of an upload. Apply always checks authority and live state.
func (m *management) planDirDeployWithTarget(ctx context.Context, dir string, args planLocalDeployArgs, target directoryDeployTarget) (any, error) {
	account, app := target.account, target.app
	fingerprint, files, size, err := fingerprintTree(dir)
	if err != nil {
		return nil, err
	}
	shape, err := m.runCLI(ctx, []string{"deploy", "--path", dir, "--name", args.App, "--app", "--plan"}, nil)
	if err != nil {
		return nil, err
	}
	if len(shape) > maxLocalShapeBytes || !json.Valid(shape) || !bytes.HasPrefix(bytes.TrimSpace(shape), []byte("{")) {
		return nil, invalid("invalid_response", "the CLI returned no app plan; run `gregale deploy --plan` in the directory")
	}
	source := &localSourcePlan{Uploaded: args.uploaded, Path: dir, Fingerprint: fingerprint, Files: files, Bytes: size, CreateOnly: args.CreateOnly, Shape: json.RawMessage(bytes.TrimSpace(shape))}
	switch {
	case target.newApp:
		source.NewApp = true
		effect := "Create app " + args.App + " and serve its first release."
		if args.CreateOnly {
			effect = "Create app " + args.App + " without deploying."
		}
		p := &releasePlan{Action: "local_deploy", AccountID: account.ID, APIBase: m.opts.APIBase, Profile: m.opts.Profile, App: args.App, Scope: api.DefaultEnvScope, Reason: args.Reason, TrafficEffect: effect, ExpiresAt: time.Now().Add(releasePlanTTL), LocalSource: source, HostedFirstDeploy: args.firstDeploy}
		if m.budgeted(account) && !args.CreateOnly {
			p.AgentBudget = m.previewDeploySettings(ctx, dir, args.App, true)
		}
		return m.savePlan(p)
	case args.CreateOnly:
		return nil, invalid("app_exists", "app already exists; plan a deploy without create_only")
	}
	health, err := m.scopedHealth(ctx, appArgs{App: args.App})
	if err != nil {
		return nil, err
	}
	if health.AppID != app.ID {
		return nil, invalid("invalid_response", "API returned inconsistent app or health identity")
	}
	if args.firstDeploy && (health.LatestDeploymentID != "" || len(health.ServingDeploymentIDs) != 0) {
		return nil, invalid("app_already_deployed", "this app already has a release; use the regular upload deploy workflow")
	}
	var budget *api.AgentBudgetPreview
	if m.budgeted(account) {
		budget = m.previewDeploySettings(ctx, dir, args.App, false)
	}
	if len(health.ServingDeploymentIDs) == 0 {
		return m.savePlan(&releasePlan{Action: "local_deploy", AccountID: account.ID, APIBase: m.opts.APIBase, Profile: m.opts.Profile, AppID: app.ID, App: args.App, Scope: api.DefaultEnvScope, Reason: args.Reason, TrafficEffect: "Deploy the first serving release of " + args.App + ".", ExpiresAt: time.Now().Add(releasePlanTTL), LocalSource: source, latestID: health.LatestDeploymentID, AgentBudget: budget, HostedFirstDeploy: args.firstDeploy})
	}
	// A serving app gets the image releases' plan, so wait and atomic
	// promotion work unchanged; staging never moves traffic.
	p, err := m.capturePlan(ctx, args.App, args.Reason, "deploy")
	if err != nil {
		return nil, err
	}
	p.LocalSource, p.TrafficEffect = source, "Upload the directory and stage a new revision at 0% traffic. Explicit promotion sends 100% to it only if the original serving release is unchanged."
	p.AgentBudget = budget
	return m.savePlan(p)
}

// firstDeployCapacity uses the control plane's observed personal account
// count and advertised limits. Organization keys may have a different quota
// subject. This is advisory; the create/deploy path still enforces capacity.
func firstDeployCapacity(account api.AccountResponse) error {
	if account.KeyOrg != nil || account.KeyApp != nil || len(account.KeyProjects) != 0 || account.Limits.DeployedApps <= 0 || account.AppCount < account.Limits.DeployedApps {
		return nil
	}
	p := api.ErrPlanLimitApps(api.Limits{Plan: api.Plan(account.Plan), DeployedApps: account.Limits.DeployedApps}, account.AppCount)
	p.Hint = "Choose an existing app only if that is your intended target, or have the owner make capacity available before planning this new app again."
	return &api.APIError{Problem: *p}
}

func (m *management) applyLocalDeploy(ctx context.Context, args applyArgs) (any, error) {
	m.mu.Lock()
	if p := m.plans[args.PlanID]; p != nil && p.localReceipt != nil && (p.Action == "deploy" || p.Action == "local_deploy") {
		receipt, err := m.completedReceipt(ctx, p)
		m.mu.Unlock()
		return receipt, err
	}
	if p := m.plans[args.PlanID]; p != nil && p.localInFlight {
		m.mu.Unlock()
		return nil, invalid("in_progress", "this plan is already being applied; retry the same plan ID when that call returns")
	}
	p, err := m.checkedLocalDeploy(ctx, args.PlanID)
	if err != nil || p.localReceipt != nil {
		m.mu.Unlock()
		if err != nil {
			return nil, err
		}
		return p.localReceipt, nil
	}
	if p.uploadApproval != nil {
		receipt, err := m.checkUploadApproval(ctx, p)
		if receipt != nil || err != nil {
			if err == nil {
				p.firstDeploySettingsPending = p.HostedFirstDeploy
				receipt, err = m.saveLocalDeployReceipt(p, receipt, time.Now())
			}
			m.mu.Unlock()
			return receipt, err
		}
	}
	if p.LocalSource.Uploaded && m.opts.uploads != nil {
		unpin, err := m.opts.uploads.pinDir(p.LocalSource.Path)
		if err != nil {
			m.mu.Unlock()
			return nil, err
		}
		defer unpin()
	}
	fingerprint, _, _, err := fingerprintTree(p.LocalSource.Path)
	if err == nil && fingerprint != p.LocalSource.Fingerprint {
		err = invalid("source_changed", "the directory changed since planning; plan again")
		if p.attempted {
			err = invalid("source_changed", "the directory changed after an attempt whose outcome is unknown; inspect the app's deployments before planning again")
		}
	}
	if err == nil && !p.attempted && p.Action == "deploy" {
		err = m.verifyBaseline(ctx, p)
	}
	if err != nil {
		m.mu.Unlock()
		return nil, err
	}
	// Ambiguous retries must reuse the same key and the same files.
	p.attempted, p.localInFlight = true, true
	if p.HostedFirstDeploy {
		if err := m.opts.uploads.retainFirstDeploy(p, m.opts.planNamespace); err != nil {
			p.localInFlight = false
			m.mu.Unlock()
			return nil, err
		}
		// Store the recovery window before submission. It outlives the
		// write deadline and contains no staged source or approval metadata.
		p.firstDeployRecoveryUntil = p.ExpiresAt.Add(firstDeployReceiptTTL)
		p.firstDeploySettingsPending = true
		if err := m.persistPlans(); err != nil {
			p.localInFlight = false
			m.mu.Unlock()
			return nil, err
		}
	}
	attempt := *p
	m.mu.Unlock()

	receipt, err := m.runLocalDeploy(ctx, &attempt)

	m.mu.Lock()
	defer m.mu.Unlock()
	p.localInFlight = false
	p.AppID, p.appHash, p.result = attempt.AppID, attempt.appHash, attempt.result
	p.firstDeploySettingsPending = attempt.firstDeploySettingsPending
	if err != nil {
		return nil, m.retainUploadApproval(ctx, p, err)
	}
	return m.saveLocalDeployReceipt(p, receipt, time.Now())
}

func (m *management) saveLocalDeployReceipt(p *releasePlan, receipt any, acceptedAt time.Time) (any, error) {
	p.localReceipt = receipt
	if p.HostedFirstDeploy {
		p.ExpiresAt = acceptedAt.Add(firstDeployReceiptTTL)
		p.firstDeployRecoveryUntil = time.Time{}
	}
	if err := m.persistPlans(); err != nil {
		return nil, err
	}
	return receipt, nil
}

// checkedLocalDeploy is checkedPlan for local deploy plans. Plans for an app
// that does not serve yet cannot use checkedPlan's existing-app capture.
func (m *management) checkedLocalDeploy(ctx context.Context, id string) (*releasePlan, error) {
	if err := m.defaultAccess(true); err != nil {
		return nil, err
	}
	p := m.plans[id]
	if p != nil && p.Action == "deploy" && p.LocalSource != nil {
		return m.checkedPlan(ctx, id, "deploy")
	}
	if !m.opts.AllowWrites {
		return nil, invalid("writes_disabled", "restart the connection with --allow-writes to enable reviewed release actions")
	}
	if p == nil || p.Action != "local_deploy" {
		return nil, invalid("invalid_plan", "plan ID is unknown or belongs to a different action or connection")
	}
	now := time.Now()
	if !now.Before(p.ExpiresAt) {
		if !p.firstDeployRecoveryActive(now) {
			delete(m.plans, id)
		}
		if p.uploadApproval != nil {
			return nil, p.uploadApproval.problem(http.StatusGone, api.CodeApprovalExpired, "Approval expired",
				"the original upload approval expired; inspect the app's deployments before creating a new plan",
				api.AgentApprovalResponse{Status: api.AgentApprovalExpired})
		}
		return nil, invalid("plan_expired", "plan expired; inspect the app's deployments before creating a new plan")
	}
	if p.LocalSource == nil {
		return nil, invalid("invalid_plan", "the reviewed source is no longer staged; inspect the app's deployments")
	}
	account, err := m.client.Whoami(ctx)
	if err != nil {
		return nil, err
	}
	if account.ID != p.AccountID {
		return nil, invalid("account_changed", "account identity changed; create a new connection and plan")
	}
	if p.localReceipt != nil || p.attempted {
		return p, nil
	}
	app, err := m.client.GetApp(ctx, p.App)
	if p.LocalSource.NewApp {
		if err == nil {
			return nil, invalid("plan_stale", "the app was created since planning; plan again")
		}
		if !notFound(err) {
			return nil, err
		}
		return p, nil
	}
	if err != nil {
		return nil, err
	}
	health, err := m.scopedHealth(ctx, appArgs{App: p.App})
	if err != nil {
		return nil, err
	}
	if app.ID != p.AppID || health.AppID != app.ID || len(health.ServingDeploymentIDs) != 0 || health.LatestDeploymentID != p.latestID {
		return nil, invalid("plan_stale", "the app changed or started serving since planning; plan again to stage at zero traffic")
	}
	return p, nil
}

func (m *management) runLocalDeploy(ctx context.Context, p *releasePlan) (any, error) {
	source := p.LocalSource
	args := []string{"deploy", "--path", source.Path, "--name", p.App, "--app"}
	if source.CreateOnly {
		// An ambiguous first attempt may already have created the app.
		if app, err := m.client.GetApp(ctx, p.App); err == nil {
			return m.createdApp(p, app)
		} else if !notFound(err) {
			return nil, err
		}
		if _, err := m.runCLI(ctx, append(args, "--create-only"), nil); err != nil {
			return nil, err
		}
		app, err := m.client.GetApp(ctx, p.App)
		if err != nil {
			return nil, err
		}
		return m.createdApp(p, app)
	}
	// The reviewed plan is the confirmation; --create-only refuses --yes.
	args = append(args, "--yes", "--no-wait", "--idempotency-key", localDeployIdempotencyKey(p.ID))
	if p.HostedFirstDeploy {
		target := p.AppID
		if target == "" {
			target = "new"
		}
		args = append(args, "--first-deploy-target", target, "--environment=")
	}
	if p.Action == "deploy" {
		args = append(args, "--no-traffic")
	}
	if source.Uploaded {
		// Resumable upload approvals bind to the original commit URL. Keep
		// the CLI checkpoint with this plan so the same CLI invocation can
		// recover that upload on retry, including after approval.
		checkpoint := uploadPlanCLIStateDir(source.Path)
		if p.HostedFirstDeploy {
			var err error
			checkpoint, err = m.opts.uploads.keepFirstDeployCheckpoint(p.ID, checkpoint)
			if err != nil {
				return nil, err
			}
		}
		ctx = context.WithValue(ctx, hostedCLIStateKey{}, checkpoint)
	}
	if p.uploadApproval != nil {
		args = append(args, "--resume-upload-id", p.uploadApproval.uploadID)
	}
	out, err := m.runCLI(ctx, args, nil)
	if err != nil {
		return nil, err
	}
	var receipt localDeployReceipt
	if err := json.Unmarshal(out, &receipt); err != nil || validateSegment(receipt.ID, "deployment_id") != nil {
		return nil, invalid("invalid_response", "the CLI returned no deployment receipt; inspect the app's deployments before retrying this plan")
	}
	value, err := m.localDeployResult(ctx, p, receipt)
	if err == nil {
		p.firstDeploySettingsPending = false
	}
	return value, err
}

type localDeployReceipt struct {
	ID            string `json:"id"`
	AppURL        string `json:"app_url"`
	TimedOut      bool   `json:"timed_out"`
	ResumeCommand string `json:"resume_command"`
}

func (m *management) localDeployResult(ctx context.Context, p *releasePlan, receipt localDeployReceipt) (any, error) {
	app, err := m.client.GetApp(ctx, p.App)
	if err != nil {
		return nil, err
	}
	if p.AppID == "" {
		p.AppID = app.ID
	}
	d, err := m.client.GetDeployment(ctx, receipt.ID)
	if err != nil {
		return nil, err
	}
	if app.ID != p.AppID || d.AppID != p.AppID || !promotionServingMatches(d.ID, receipt.ID) ||
		normalizedScope(d.Scope) != api.DefaultEnvScope || (p.Action == "deploy" && d.TrafficPercent != 0) {
		return nil, invalid("invalid_response", "the deployment belongs to another app or scope, or carries traffic; inspect deployments before retrying")
	}
	result := map[string]any{"plan_id": p.ID, "account_id": p.AccountID, "app": p.App, "deployment": projectDeployment(d)}
	if receipt.AppURL != "" {
		result["app_url"] = receipt.AppURL
	}
	if receipt.TimedOut {
		result["resume_command"] = receipt.ResumeCommand
	}
	if p.Action == "deploy" {
		// The CLI may reconcile gregale.yaml settings while staging. Promotion
		// guards against changes after this point; its traffic switch stays
		// atomic on the planned serving release.
		hash, err := appConfigurationHash(app)
		if err != nil {
			return nil, err
		}
		p.appHash, p.result = hash, &d
		result["next"] = "Wait with gregale_wait_deployment, check the staged revision, then promote with gregale_promote_deployment and this plan ID."
	} else {
		result["next"] = "Wait with gregale_wait_deployment until the deployment is live, then request app_url."
	}
	return result, nil
}

func (m *management) createdApp(p *releasePlan, app api.AppResponse) (any, error) {
	if app.ID == "" || app.Slug != p.App {
		return nil, invalid("invalid_response", "API returned an inconsistent app identity")
	}
	p.AppID = app.ID
	return map[string]any{"plan_id": p.ID, "account_id": p.AccountID, "app": projectApp(app), "next": "Set variables with gregale_plan_env_change, then plan a local deploy without create_only."}, nil
}

func envChangeInput(values map[string]string) ([]string, []byte, error) {
	if len(values) == 0 || len(values) > maxEnvChangeKeys {
		return nil, nil, invalid("invalid_argument", fmt.Sprintf("values must hold between 1 and %d variables", maxEnvChangeKeys))
	}
	keys := make([]string, 0, len(values))
	for key, value := range values {
		if !envKey.MatchString(key) {
			return nil, nil, invalid("invalid_argument", "variable names must match ^[A-Za-z][A-Za-z0-9_]*$")
		}
		if !utf8.ValidString(value) || strings.ContainsAny(value, "\r\n\x00") {
			return nil, nil, invalid("invalid_argument", "values must be valid UTF-8 without newlines or NUL bytes")
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var stdin bytes.Buffer
	for _, key := range keys {
		stdin.WriteString(key + "=" + values[key] + "\n")
	}
	return keys, stdin.Bytes(), nil
}

// secretRefusal turns a strict-scan rejection into guidance that keeps the
// secret out of the conversation.
func secretRefusal(err error, app string) error {
	var apiErr *api.APIError
	if err == nil || errors.As(err, &apiErr) && apiErr.Problem.Code == "secret_scan_strict" {
		return invalid("secret_detected", "a variable looks like a credential, by its name or its value, and was not set. Call gregale_request_secret so the user enters it on Gregale's page, or ask them to run `gregale env set "+app+" KEY` themselves; never ask for or pass a secret value in a tool call")
	}
	return err
}

// runCLI returns stdout of a successful command. A failed command returns the
// Problem object the CLI wrote to stderr, so codes and hints reach the agent.
func (m *management) runCLI(ctx context.Context, args []string, stdin []byte) ([]byte, error) {
	result, err := m.opts.LocalCLI(ctx, args, stdin)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return nil, ctxErr
	}
	if err != nil {
		return nil, invalid("cli_unavailable", "could not run the local gregale CLI: "+err.Error())
	}
	if result.ExitCode == 0 {
		return result.Stdout, nil
	}
	return nil, cliProblem(result)
}

// cliProblem is the error of a failed CLI command: the Problem object it wrote
// to stderr when there is one, so codes and hints reach the agent.
func cliProblem(result LocalCLIResult) error {
	var problem api.Problem
	stderr := bytes.TrimSpace(result.Stderr)
	candidates := [][]byte{stderr}
	lines := bytes.Split(stderr, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		candidates = append(candidates, lines[i])
	}
	for _, candidate := range candidates {
		if json.Unmarshal(candidate, &problem) == nil && (problem.Code != "" || problem.Title != "") {
			return &api.APIError{Problem: problem}
		}
		problem = api.Problem{}
	}
	first, _, _ := bytes.Cut(stderr, []byte("\n"))
	return invalid("cli_failed", fmt.Sprintf("gregale exited with code %d: %s", result.ExitCode, first))
}

func notFound(err error) bool {
	var apiErr *api.APIError
	return errors.As(err, &apiErr) && apiErr.Problem.Status == 404
}

// localProjectDir accepts an existing, absolute project directory. The
// filesystem root, the home directory and its ancestors are refused, as is a
// directory under a linked project context, whose deploys target project
// environments. An app-only link is accepted: `gregale deploy` writes one into
// every directory it deploys, so refusing it let an agent deploy a directory
// only once. When app is set, the link must name that app.
func localProjectDir(path, app string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", invalid("invalid_path", "path must be an absolute directory path")
	}
	dir := filepath.Clean(path)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return "", invalid("invalid_path", "path must be an existing directory, not a file or symbolic link")
	}
	home, _ := os.UserHomeDir()
	if dir == filepath.Dir(dir) || home != "" && (dir == home || strings.HasPrefix(home, dir+string(filepath.Separator))) {
		return "", invalid("invalid_path", "refusing to deploy the filesystem root or the home directory; choose the project directory")
	}
	for at := dir; ; at = filepath.Dir(at) {
		if err := checkLocalLink(filepath.Join(at, ".gregale", "project.json"), app); err != nil {
			return "", err
		}
		if at == filepath.Dir(at) {
			return dir, nil
		}
	}
}

// checkLocalLink refuses a project link (project or environment set), an
// unreadable link, and an app-only link that names another app.
func checkLocalLink(path, app string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	var link struct {
		Project     string `json:"project"`
		App         string `json:"app"`
		Environment string `json:"environment"`
	}
	if err != nil || len(data) > 64<<10 || json.Unmarshal(data, &link) != nil || link.Project != "" || link.Environment != "" {
		return invalid("linked_project", "this directory is linked to a Gregale project; deploy it with `gregale deploy` or the project release tools")
	}
	if app != "" && link.App != "" && link.App != app {
		return invalid("linked_app", fmt.Sprintf("this directory is linked to app %s; deploy it to %s, or remove .gregale/project.json to deploy it as another app", link.App, link.App))
	}
	return nil
}

// fingerprintTree hashes the path, contents, size, mode and modification time of every
// regular file outside .git, in lexical order. Apply refuses a changed tree.
//
// What `gregale deploy` writes for itself is left out, because the deploy
// being reviewed writes it: a deploy that creates an app links the
// directory to it (rememberCreatedApp in cmd/gregale), saving
// .gregale/project.json and adding .gregale/ to the root .gitignore. When the
// upload commit then waited for a person's approval, the approved retry saw
// a changed tree and failed with source_changed, so every first deploy of a
// new app needed a second plan and a second approval (ChatGPT review
// account, 2026-11-27). The CLI never uploads its local context
// (cliLocalContext in cmd/gregale/pack.go), and the .gitignore is hashed
// without the CLI's own lines, so every other edit still counts.
func fingerprintTree(dir string) (string, int, int64, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", 0, 0, invalid("invalid_path", "could not open the project directory")
	}
	defer func() { _ = root.Close() }()
	h := sha256.New()
	files := 0
	var size int64
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if entry.Name() == ".git" && path != dir || cliLocalContext(path, true) {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() || cliLocalContext(path, false) {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == ".gitignore" {
			ignore, err := root.ReadFile(rel)
			if err != nil {
				return err
			}
			if ignore = withoutCLIIgnoreLines(ignore); len(ignore) == 0 {
				return nil
			}
			if files++; files > maxLocalSourceFiles {
				return invalid("source_too_large", fmt.Sprintf("the directory holds more than %d files; deploy it with `gregale deploy`", maxLocalSourceFiles))
			}
			size += int64(len(ignore))
			_, err = fmt.Fprintf(h, "%s\x00%d\x00ignore\n", rel, len(ignore))
			if err == nil {
				_, err = h.Write(ignore)
			}
			return err
		}
		if files++; files > maxLocalSourceFiles {
			return invalid("source_too_large", fmt.Sprintf("the directory holds more than %d files; deploy it with `gregale deploy`", maxLocalSourceFiles))
		}
		size += info.Size()
		_, err = fmt.Fprintf(h, "%s\x00%d\x00%o\x00%d\n", filepath.ToSlash(rel), info.Size(), info.Mode().Perm(), info.ModTime().UnixNano())
		if err != nil {
			return err
		}
		f, err := root.Open(rel)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		_, err = io.Copy(h, f)
		return err
	})
	var local *inputError
	if errors.As(err, &local) {
		return "", 0, 0, err
	}
	if err != nil {
		return "", 0, 0, invalid("invalid_path", "could not read the project directory: "+err.Error())
	}
	return hex.EncodeToString(h.Sum(nil)), files, size, nil
}

// cliLocalContext reports a path under a .gregale directory that only the
// CLI on this machine uses and never uploads: the app link a deploy saves,
// local job defaults and accepted-run receipts. It mirrors cliLocalContext
// in cmd/gregale/pack.go; the rest of .gregale/ ships and is fingerprinted.
func cliLocalContext(path string, isDir bool) bool {
	if filepath.Base(filepath.Dir(path)) != ".gregale" {
		return false
	}
	switch base := filepath.Base(path); {
	case isDir:
		return base == "accepted-runs"
	default:
		return base == "project.json" || base == "jobs.json"
	}
}

// withoutCLIIgnoreLines is a .gitignore without its blank lines and the
// lines the CLI adds when it links a directory (ensureProjectContextIgnored
// in cmd/gregale): its comment and the .gregale/ entry. Empty means the file
// holds nothing else, as when the CLI created it.
func withoutCLIIgnoreLines(data []byte) []byte {
	var out []byte
	for line := range strings.SplitSeq(string(data), "\n") {
		switch strings.TrimSpace(line) {
		case "", "# Gregale local project context", ".gregale", ".gregale/", "/.gregale", "/.gregale/":
			continue
		}
		out = append(out, line...)
		out = append(out, '\n')
	}
	return out
}
