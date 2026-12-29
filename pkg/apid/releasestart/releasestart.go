// Package releasestart starts a project's first production release set from the
// deployments that serve its production now (ADR-20261223170000).
package releasestart

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/releaseevents"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	// The whole start must answer within api.ProjectReleaseStartTimeout.
	// bindTimeout bounds making the bucket keys, and then the database logins,
	// one after another on each database. readyTimeout bounds making the copies and the wait for them to
	// answer; a cold boot is a few seconds.
	bindTimeout    = 35 * time.Second
	readyTimeout   = 60 * time.Second
	cleanupTimeout = 10 * time.Second
	// unbindTimeout bounds the wait for logins to be revoked. Those not done
	// by then are already marked and are revoked in the background.
	unbindTimeout = 8 * time.Second
	// syncWait bounds the wait for a secret sync that runs just when the
	// release is published. A run takes a few seconds.
	syncWait      = 5 * time.Second
	syncRetry     = 500 * time.Millisecond
	checkParallel = 8
)

// Store is what a start reads and writes besides the start's own store.
type Store interface {
	AppByID(context.Context, string) (state.App, error)
	DeploymentByID(context.Context, string) (state.Deployment, error)
	MarkDeploymentSuperseded(context.Context, string) error
}

// Steps are apid's deployment operations.
type Steps struct {
	// Admit refuses a caller who may not release the app to production. It
	// runs before anything changes.
	Admit func(ctx context.Context, app state.App) *api.Problem
	// NeedsApproval reports whether the app's releases wait for approval.
	NeedsApproval func(ctx context.Context, app state.App) (bool, error)
	// Bind gives the app a production binding like the default one with
	// sourceID, on the same database. It returns the binding it created, also
	// beside a problem, and nothing for one that existed.
	Bind func(ctx context.Context, app state.App, sourceID string) (string, *api.Problem)
	// Unbind deletes a binding Bind created.
	Unbind func(ctx context.Context, app state.App, bindingID string) error
	// BindBucket gives the app a production key like its default bucket binding
	// sourceID, on the same bucket. A failed start revokes it with the copied
	// values; BucketKeyRevoked then records that.
	BindBucket       func(ctx context.Context, app state.App, sourceID string) (state.ProjectReleaseStartBucketKey, *api.Problem)
	BucketKeyRevoked func(ctx context.Context, app state.App, key state.ProjectReleaseStartBucketKey)
	// Copy creates a live deployment of the source's artifact in production
	// that takes no traffic.
	Copy func(ctx context.Context, source state.Deployment) (state.Deployment, error)
	// Retired tells the scheduler that a copy ended. Its instances would
	// otherwise hold the app's slots until the reaper finds them, and a start
	// retried right away could not boot its copies.
	Retired func(ctx context.Context, member state.ProjectReleaseMember)
	// Guard applies the checks a published release's members must pass.
	Guard func(ctx context.Context, members []state.ProjectReleaseMember) *api.Problem
	// Challenge authorizes one deployment's probe and returns its token.
	Challenge func(ctx context.Context, appID, deploymentID string) (string, error)
	Probe     func(ctx context.Context, slug, deploymentID, token, method, path string) (routeprobe.Outcome, error)
	// ChallengeDelay lets every gateway receive a challenge.
	ChallengeDelay time.Duration
	Warn           func(msg string, args ...any)
}

type Service struct {
	Store  Store
	Starts state.ProjectReleaseStartStore
	Active state.ProjectReleaseSetReader
	Steps  Steps
}

// Preview is a plan with what applying it needs.
type Preview struct {
	Plan    api.ProjectReleaseStartPlan
	Start   state.ProjectReleaseStart
	Replace bool
	apps    map[string]state.App
}

func (s Service) Preview(ctx context.Context, project state.Project, limits api.Limits, replace bool) (Preview, error) {
	start, err := s.Starts.ProjectReleaseStart(ctx, project.AccountID, project.ID)
	if err != nil {
		return Preview{}, err
	}
	out := Preview{Start: start, Replace: replace, apps: map[string]state.App{}}
	out.Plan = api.ProjectReleaseStartPlan{ProjectSlug: project.Slug, Environment: "production", PlanHash: planHash(start, replace),
		Apps: []api.ProjectReleaseStartApp{}, Blockers: blockers(start, limits, replace)}
	for i, item := range start.Apps {
		app, err := s.Store.AppByID(ctx, item.AppID)
		if err != nil {
			return Preview{}, fmt.Errorf("read app %s: %w", item.Slug, err)
		}
		out.apps[app.ID] = app
		if start.ActiveReleaseID == "" {
			gated, err := s.Steps.NeedsApproval(ctx, app)
			if err != nil {
				return Preview{}, fmt.Errorf("read release approvals of %s: %w", item.Slug, err)
			}
			if gated {
				out.Plan.Blockers = append(out.Plan.Blockers, api.ProjectReleaseStartBlocker{Code: "approval_required", App: item.Slug,
					Message: "the app's releases need approval, which a release start cannot wait for; remove the approval policy, start, and set it again"})
			}
		}
		if i == 0 || item.RetentionSeconds < out.Plan.TTLSeconds {
			out.Plan.TTLSeconds = item.RetentionSeconds
		}
		view := api.ProjectReleaseStartApp{App: item.Slug, DeploymentID: item.SourceDeploymentID, Checked: checkable(app),
			Variables: append([]string{}, item.Variables...), Secrets: append([]string{}, item.Secrets...)}
		for _, b := range item.Postgres {
			if b.SourceID != "" && b.ProductionID == "" {
				view.PostgresBindings = append(view.PostgresBindings, b.EnvironmentKey)
			}
		}
		for _, b := range item.Buckets {
			if b.SourceID != "" && b.ProductionID == "" {
				view.BucketBindings = append(view.BucketBindings, b.Prefix)
			}
		}
		for _, y := range item.Syncs {
			if !y.Production {
				view.SecretSyncs = append(view.SecretSyncs, y.Source)
			}
		}
		if replace {
			view.ReplacedVariables, view.ReplacedSecrets = item.ChangedVariables, item.ChangedSecrets
		}
		out.Plan.Apps = append(out.Plan.Apps, view)
	}
	out.Plan.Ready = len(out.Plan.Blockers) == 0
	return out, nil
}

// planHash covers everything the plan shows: both lanes and the choice to
// replace production values.
func planHash(start state.ProjectReleaseStart, replace bool) string {
	sum := sha256.Sum256([]byte(start.Hash + "/" + start.ProductionHash + "/" + strconv.FormatBool(replace)))
	return hex.EncodeToString(sum[:])
}

// checkable reports whether a probe can reach the app through the gateway.
// Workers and jobs have no request listener (schedd's refusesRequestWake).
func checkable(app state.App) bool {
	mode := app.Manifest.ExecutionMode
	return mode != api.ExecutionModeWorker && mode != api.ExecutionModeJob && app.WorkloadClass != state.WorkloadClassWorker &&
		app.Visibility != api.AppVisibilityInternal
}

var connectionNames = map[string]string{
	"managed_secret": "a managed secret",
	"operations":     "operations",
	"mcp_readiness":  "an MCP readiness policy", "binding_policy": "an enforced binding policy",
}

func blockers(start state.ProjectReleaseStart, limits api.Limits, replace bool) []api.ProjectReleaseStartBlocker {
	out := []api.ProjectReleaseStartBlocker{}
	add := func(code, app, format string, args ...any) {
		out = append(out, api.ProjectReleaseStartBlocker{Code: code, App: app, Message: fmt.Sprintf(format, args...)})
	}
	if start.ActiveReleaseID != "" {
		add("already_started", "", "the project already has an active production release; deploy the next one with gregale deploy --project --atomic")
		return out
	}
	if len(start.Apps) == 0 {
		add("no_apps", "", "the project has no apps in production")
	}
	if len(start.Apps) > api.ProjectReleaseSetMaxMembers {
		add("too_many_apps", "", "a release holds at most %d apps; the project has %d", api.ProjectReleaseSetMaxMembers, len(start.Apps))
	}
	for _, app := range start.Apps {
		appBlockers(app, limits, replace, add)
	}
	bucketKeyBlockers(start, add)
	return out
}

func appBlockers(app state.ProjectReleaseStartApp, limits api.Limits, replace bool, add func(code, app, format string, args ...any)) {
	switch {
	case app.ProductionServing:
		add("production_serving", app.Slug, "a deployment made with --env production already serves the app; publish it with POST /v1/projects/{slug}/environments/production/release-sets")
	case app.RoutedDeployments == 0:
		add("not_deployed", app.Slug, "the app has no running production deployment; deploy it first")
	case app.SourceDeploymentID == "":
		add("rollout_in_progress", app.Slug, "production traffic is split between deployments; finish or abort the rollout first")
	}
	if app.RetentionSeconds <= 0 {
		add("retention_required", app.Slug, "a release keeps the previous version for a while; set how long with gregale app %s --revision-pin-ttl 1h", app.Slug)
	}
	for _, kind := range app.Connections {
		name := connectionNames[kind]
		if name == "" {
			name = kind
		}
		add("connection_not_supported", app.Slug, "the app uses %s, which a release start cannot move yet", name)
	}
	postgresBlockers(app, limits, add)
	bucketBlockers(app, add)
	for _, y := range app.Syncs {
		if y.Production {
			add("production_sync_exists", app.Slug, "the secret sync %s from %s writes production, which no deployment reads today; delete it first and let the one that serves production move there", y.ID, y.Source)
		}
	}
	if changed := append(append([]string{}, app.ChangedVariables...), app.ChangedSecrets...); len(changed) > 0 && !replace {
		add("production_values_differ", app.Slug, "production has other values for %s, which no deployment reads today; replace them with --replace-production-values", strings.Join(changed, ", "))
	}
	variables, secrets := app.VariableCount, app.SecretCount
	if replace {
		variables, secrets = variables-app.ProductionOnlyVariables, secrets-app.ProductionOnlySecrets
	}
	if variables > limits.EnvVarsMax {
		add("variable_limit", app.Slug, "the copy needs room for %d variables and the plan allows %d", variables, limits.EnvVarsMax)
	}
	if secrets > limits.SecretCountMax {
		add("secret_limit", app.Slug, "the copy needs room for %d secrets and the plan allows %d", secrets, limits.SecretCountMax)
	}
}

func postgresBlockers(app state.ProjectReleaseStartApp, limits api.Limits, add func(code, app, format string, args ...any)) {
	for _, b := range app.Postgres {
		switch b.Blocked {
		case "":
		case state.ReleaseStartBindingNotReady:
			add("database_binding_not_ready", app.Slug, "the database binding %s is being created, rotated, switched or deleted; try again when it is ready", b.EnvironmentKey)
		case state.ReleaseStartBindingDiffers:
			add("production_binding_differs", app.Slug, "production has another database binding under %s, which no deployment uses today; delete binding %s first", b.EnvironmentKey, b.ProductionID)
		case state.ReleaseStartBindingTimeouts:
			add("connection_not_supported", app.Slug, "the database binding %s has its own timeouts, which a release start cannot move yet", b.EnvironmentKey)
		default:
			add("connection_not_supported", app.Slug, "the database binding %s is a %s login, which a release start cannot move yet", b.EnvironmentKey, b.Access)
		}
	}
	missing := slices.ContainsFunc(app.Postgres, func(b state.ProjectReleaseStartPostgres) bool { return b.ProductionID == "" })
	if missing && app.PostgresBindingCount > limits.PostgresBindingsPerAppMax {
		add("database_binding_limit", app.Slug, "the start needs room for %d database bindings and the plan allows %d per app", app.PostgresBindingCount, limits.PostgresBindingsPerAppMax)
	}
}

func bucketBlockers(app state.ProjectReleaseStartApp, add func(code, app, format string, args ...any)) {
	for _, b := range app.Buckets {
		switch b.Blocked {
		case state.ReleaseStartBindingNotReady:
			add("bucket_not_ready", app.Slug, "the bucket %s is being created or deleted; try again when it is ready", b.BucketName)
		case state.ReleaseStartBindingDiffers:
			add("production_binding_differs", app.Slug, "production has another bucket binding for the %s_* variables, which no deployment uses today; delete binding %s on bucket %s first", b.Prefix, b.ProductionID, b.BucketName)
		}
	}
	if app.BucketsCloning {
		add("environment_clone_running", app.Slug, "an environment is being cloned from production with this app's buckets; try again when the clone is ready or cleaned up")
	}
	for _, name := range app.BucketClashes {
		add("production_bucket_exists", app.Slug, "production has another bucket named %s, so the one in use cannot move there; delete the production bucket no deployment uses first", name)
	}
}

// bucketKeyBlockers reports buckets without room for the new keys. Several
// apps can hold keys on one bucket.
func bucketKeyBlockers(start state.ProjectReleaseStart, add func(code, app, format string, args ...any)) {
	missing := map[string]int{}
	for _, app := range start.Apps {
		for _, b := range app.Buckets {
			if b.ProductionID != "" {
				continue
			}
			missing[b.BucketID]++
			if missing[b.BucketID]+b.BucketKeys == api.MaxObjectS3CredentialsPerBucket+1 {
				add("bucket_key_limit", app.Slug, "bucket %s has %d keys and needs room for more; a bucket holds at most %d, so revoke one that is not used", b.BucketName, b.BucketKeys, api.MaxObjectS3CredentialsPerBucket)
			}
		}
	}
}

func changedProblem() *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "Production changed",
		"an app, value or deployment changed after the plan, or a secret sync is running; production still serves as before. Plan again")
}

// syncRunning names a secret sync that is running, or answers "".
func syncRunning(start state.ProjectReleaseStart) string {
	for _, app := range start.Apps {
		for _, y := range app.Syncs {
			if y.Running {
				return y.ID
			}
		}
	}
	return ""
}

// publish makes the release current. A secret sync's run refuses it, so when
// that is all that changed since the plan it waits for the run to end.
func (s Service) publish(ctx context.Context, project state.Project, preview Preview, members []state.ProjectReleaseMember) (state.ProjectReleaseSet, error) {
	for deadline := time.Now().Add(syncWait); ; {
		release, err := s.Starts.PublishFirstProjectRelease(ctx, project.AccountID, project.ID, preview.Start.Hash, preview.Plan.TTLSeconds, members)
		if !errors.Is(err, state.ErrConflict) || !time.Now().Before(deadline) {
			return release, err
		}
		now, readErr := s.Starts.ProjectReleaseStart(ctx, project.AccountID, project.ID)
		if readErr != nil || now.Hash != preview.Start.Hash || now.ActiveReleaseID != "" || syncRunning(now) == "" || !sleep(ctx, syncRetry) {
			return release, err
		}
	}
}

// Apply runs a ready preview. Until the final transaction production keeps
// serving the default lane, and a failure removes what the start created.
func (s Service) Apply(ctx context.Context, project state.Project, preview Preview) (state.ProjectReleaseSet, *api.Problem) {
	for _, item := range preview.Start.Apps {
		if problem := s.Steps.Admit(ctx, preview.apps[item.AppID]); problem != nil {
			return state.ProjectReleaseSet{}, problem
		}
	}
	if id := syncRunning(preview.Start); id != "" {
		return state.ProjectReleaseSet{}, api.NewProblem(http.StatusConflict, api.CodeConflict, "Secret sync running",
			"the secret sync "+id+" is running and nothing was changed; start again when it is done, usually in a few seconds")
	}
	copied, err := s.Starts.CopyProjectReleaseStartValues(ctx, project.AccountID, project.ID, preview.Start, preview.Replace)
	if errors.Is(err, state.ErrConflict) {
		return state.ProjectReleaseSet{}, changedProblem()
	}
	if err != nil {
		return state.ProjectReleaseSet{}, s.unavailable("copy production values", err)
	}
	var members []state.ProjectReleaseMember
	made, problem := s.bind(ctx, preview)
	if problem == nil {
		prepareCtx, cancel := context.WithTimeout(ctx, readyTimeout)
		defer cancel()
		members, problem = s.prepare(prepareCtx, preview)
	}
	if problem == nil {
		var release state.ProjectReleaseSet
		release, err = s.publish(ctx, project, preview, members)
		if err == nil {
			return release, nil
		}
		problem = releaseevents.ProjectReleaseProblem(err)
		if problem == nil && errors.Is(err, state.ErrConflict) {
			problem = changedProblem()
		}
		if problem == nil {
			problem = s.unavailable("publish the release", err)
		}
	}
	return s.settle(ctx, project, copied, made, members, problem)
}

type boundDatabase struct {
	app state.App
	id  string
}

type boundBucket struct {
	app state.App
	key state.ProjectReleaseStartBucketKey
}

// bound is what bind created.
type bound struct {
	databases []boundDatabase
	buckets   []boundBucket
}

// bind gives every app its production bucket keys and database bindings and
// returns the ones it created. Bindings of one database are made one after another, because a
// provider runs one operation on a database at a time. When time runs out it
// returns none, so the ones made stay: the next start continues with them, and
// a project with many bindings gets there.
func (s Service) bind(ctx context.Context, preview Preview) (bound, *api.Problem) {
	ctx, cancel := context.WithTimeout(ctx, bindTimeout)
	defer cancel()
	var made bound
	var problem *api.Problem
	if made.buckets, problem = s.bindBuckets(ctx, preview); problem == nil {
		made.databases, problem = s.bindDatabases(ctx, preview)
	}
	if problem != nil && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return bound{}, api.ErrCapacity(fmt.Sprintf("the production database logins and bucket keys need more time; production still serves as before. %d were created and are kept; plan and start again to continue", len(made.databases)+len(made.buckets)))
	}
	return made, problem
}

// bindBuckets makes the keys one after another: each is a few local writes.
func (s Service) bindBuckets(ctx context.Context, preview Preview) (made []boundBucket, problem *api.Problem) {
	for _, item := range preview.Start.Apps {
		for _, b := range item.Buckets {
			if b.ProductionID != "" {
				continue
			}
			key, problem := s.Steps.BindBucket(ctx, preview.apps[item.AppID], b.SourceID)
			if problem != nil {
				return made, problem
			}
			made = append(made, boundBucket{preview.apps[item.AppID], key})
		}
	}
	return made, nil
}

func (s Service) bindDatabases(ctx context.Context, preview Preview) ([]boundDatabase, *api.Problem) {
	type request struct {
		app    state.App
		source string
	}
	databases := map[string][]request{}
	for _, item := range preview.Start.Apps {
		for _, b := range item.Postgres {
			if b.ProductionID == "" {
				databases[b.DatabaseID] = append(databases[b.DatabaseID], request{preview.apps[item.AppID], b.SourceID})
			}
		}
	}
	var (
		mu    sync.Mutex
		wg    sync.WaitGroup
		made  []boundDatabase
		first *api.Problem
	)
	slots := make(chan struct{}, checkParallel)
	for _, requests := range databases {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			for _, r := range requests {
				mu.Lock()
				failed := first != nil
				mu.Unlock()
				if failed {
					return
				}
				id, problem := s.Steps.Bind(ctx, r.app, r.source)
				mu.Lock()
				if id != "" {
					made = append(made, boundDatabase{r.app, id})
				}
				if problem != nil && first == nil {
					first = problem
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return made, first
}

// unbind revokes the bindings a failed start created. They are already marked
// for deletion, so one that is not finished here is retried in the background.
func (s Service) unbind(ctx context.Context, bound []boundDatabase) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), unbindTimeout)
	defer cancel()
	var wg sync.WaitGroup
	slots := make(chan struct{}, checkParallel)
	for _, b := range bound {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if err := s.Steps.Unbind(ctx, b.app, b.id); err != nil {
				s.Steps.Warn("project release start could not delete a database binding", "binding_id", b.id, "err", err)
			}
		})
	}
	wg.Wait()
}

func (s Service) unavailable(step string, err error) *api.Problem {
	s.Steps.Warn("project release start failed", "step", step, "err", err)
	return api.ErrCapacity("could not " + step + "; production still serves as before, retry")
}

// settle removes a failed start's copies. When the publication's result was
// lost but it did commit, the release is active and nothing is removed.
func (s Service) settle(ctx context.Context, project state.Project, copied state.ProjectReleaseStartCopy, made bound, members []state.ProjectReleaseMember, problem *api.Problem) (state.ProjectReleaseSet, *api.Problem) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	active, err := s.Active.ActiveProjectReleaseSet(ctx, project.AccountID, project.ID, "production")
	if err == nil {
		if sameMembers(active.Members, members) {
			return active, nil
		}
	} else if !errors.Is(err, state.ErrNotFound) {
		s.Steps.Warn("project release start cleanup skipped", "project_id", project.ID, "err", err)
		return state.ProjectReleaseSet{}, problem
	}
	s.retire(ctx, members)
	for _, b := range made.databases {
		copied.Bindings = append(copied.Bindings, b.id)
	}
	for _, b := range made.buckets {
		copied.BucketKeys = append(copied.BucketKeys, b.key)
	}
	switch err := s.Starts.DiscardProjectReleaseStartValues(ctx, project.AccountID, project.ID, copied); {
	case err == nil:
		for _, b := range made.buckets {
			s.Steps.BucketKeyRevoked(ctx, b.app, b.key)
		}
		s.unbind(ctx, made.databases)
	case errors.Is(err, state.ErrConflict):
		// Another start won: its release uses these values and bindings.
	default:
		s.Steps.Warn("project release start could not remove copied values and bindings", "project_id", project.ID, "err", err)
	}
	return state.ProjectReleaseSet{}, problem
}

// retire ends the copies a failed start made, a few at a time so one busy app
// does not use up the cleanup time of the others.
func (s Service) retire(ctx context.Context, members []state.ProjectReleaseMember) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, checkParallel)
	for _, member := range members {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if err := s.Store.MarkDeploymentSuperseded(ctx, member.DeploymentID); err != nil {
				s.Steps.Warn("project release start could not retire a copy", "deployment_id", member.DeploymentID, "err", err)
				return
			}
			s.Steps.Retired(ctx, member)
		})
	}
	wg.Wait()
}

func sameMembers(a, b []state.ProjectReleaseMember) bool {
	if len(a) != len(b) || len(a) == 0 {
		return false
	}
	want := map[state.ProjectReleaseMember]bool{}
	for _, member := range a {
		want[member] = true
	}
	for _, member := range b {
		if !want[member] {
			return false
		}
	}
	return true
}

// prepare copies every deployment and waits until each checkable copy answers.
// It returns the copies made so far with any problem, so they can be retired.
func (s Service) prepare(ctx context.Context, preview Preview) ([]state.ProjectReleaseMember, *api.Problem) {
	members := make([]state.ProjectReleaseMember, 0, len(preview.Start.Apps))
	for _, app := range preview.Start.Apps {
		source, err := s.Store.DeploymentByID(ctx, app.SourceDeploymentID)
		if err != nil {
			return members, s.unavailable("read the deployment of "+app.Slug, err)
		}
		created, err := s.Steps.Copy(ctx, source)
		if created.ID != "" {
			members = append(members, state.ProjectReleaseMember{AppID: app.AppID, DeploymentID: created.ID})
		}
		if err != nil {
			return members, s.unavailable("copy the deployment of "+app.Slug, err)
		}
	}
	if problem := s.Steps.Guard(ctx, members); problem != nil {
		return members, problem
	}
	if failed := s.check(ctx, preview, members); len(failed) > 0 {
		return members, api.NewProblem(http.StatusConflict, api.CodeConflict, "Release copy is not ready",
			"the production copy of "+strings.Join(failed, ", ")+" did not answer without a server error; production still serves as before")
	}
	return members, nil
}

// check returns the slugs whose copy did not answer in time.
func (s Service) check(ctx context.Context, preview Preview, members []state.ProjectReleaseMember) []string {
	results := make([]string, len(members))
	var wg sync.WaitGroup
	slots := make(chan struct{}, checkParallel)
	for i, member := range members {
		app := preview.apps[member.AppID]
		if !checkable(app) {
			continue
		}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if !s.answers(ctx, app, member.DeploymentID) {
				results[i] = app.Slug
			}
		})
	}
	wg.Wait()
	var failed []string
	for _, slug := range results {
		if slug != "" {
			failed = append(failed, slug)
		}
	}
	return failed
}

func (s Service) answers(ctx context.Context, app state.App, deploymentID string) bool {
	path := app.Manifest.HealthPath
	if path == "" {
		path = "/"
	}
	for ctx.Err() == nil {
		// A challenge is short-lived, so every attempt gets its own.
		token, err := s.Steps.Challenge(ctx, app.ID, deploymentID)
		if err != nil {
			s.Steps.Warn("project release start probe", "deployment_id", deploymentID, "err", err)
		}
		if !sleep(ctx, s.Steps.ChallengeDelay) {
			return false
		}
		if err != nil {
			continue
		}
		outcome, err := s.Steps.Probe(ctx, app.Slug, deploymentID, token, http.MethodGet, path)
		if err == nil && outcome != routeprobe.Unattributed && outcome != routeprobe.ServerError {
			return true
		}
	}
	return false
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}
