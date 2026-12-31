package apidserver

// Source-ref manifest support keeps GitHub deployments equivalent to local
// source deployments. The archive fetched by githubd is the trust root: the
// server reads gregale.yaml from that exact immutable source before it accepts
// the build, so a CI checkout's local working directory cannot affect the
// deployment.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"path"
	"reflect"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/managedrealtime"
	"github.com/onebox-faas/faas/pkg/apid/triggerinput"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/eventfilter"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/tarball"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

const sourceRefManifestMaxBytes = api.SourceManifestMaxBytes

type deploymentReleaseCommand struct {
	command []string
	shell   bool
}

type sourceRefManifestStaged struct {
	accountID             string
	appID                 string
	baselineDeploymentID  string
	edgeRuleChanges       []sourceRefManifestEdgeRuleChange
	cronIDs               []string
	cronIntent            *api.DeploymentCronStagingRequest
	triggerIDs            []string
	triggerWorkChanges    []sourceRefTriggerWorkBindingChange
	eventSubscriptionIDs  []string
	eventWorkChanges      []sourceRefEventWorkBindingChange
	eventRetryChanges     []sourceRefEventRetryChange
	eventVersionChanges   []sourceRefEventVersionsChange
	workPolicyChanges     []sourceRefWorkPolicyChange
	bindingIDs            []string
	queueBindingChanges   []sourceRefQueueBindingChange
	scalingChanged        bool
	previousScalingPolicy *state.ScalingPolicy
	appliedScalingPolicy  *state.ScalingPolicy
	retryPolicyChanged    bool
	previousRetryPolicy   json.RawMessage
	appliedRetryPolicy    json.RawMessage
	lifecycleChanged      bool
	previousLifecycle     state.AppManifest
	appliedLifecycle      state.AppManifest
	// volumesChanged, previousVolumes and appliedVolumes undo a volumes block
	// (ADR-20261228093500).
	volumesChanged  bool
	previousVolumes []agentstore.AppVolume
	appliedVolumes  []agentstore.AppVolume
	// postgresChanges is the validated gregale.yaml postgres_changes block,
	// stored with the deployment and reconciled when it serves production.
	postgresChanges          *deploymentPostgresChanges
	reconcilePostgresChanges bool
	// agentCard is the checked agent.card of the deploy, stored
	// with the deployment (ADR-20261218143724 §2.1).
	agentCard []byte
	// buildAccess applies the access declaration with build acceptance.
	buildAccess func(context.Context) context.Context

	// ADR-20261031130000: subscriptions this deploy disabled or re-enabled,
	// restored if the deploy rolls back.
	eventSubscriptionsEnabled []sourceRefEventSubscriptionToggle
	// eventSubscriptionIntent is the production deploy's declared set, applied
	// when its deployment serves all production traffic (ADR-20261101030512).
	// nil records no intent.
	eventSubscriptionIntent *state.DeploymentEventSubscriptionConfig
}

// sourceRefEventSubscriptionToggle names a subscription a deploy turned back
// on; its own account id addresses it on rollback.
type sourceRefEventSubscriptionToggle struct {
	id, accountID string
}

type sourceRefEventWorkBindingChange struct {
	subscriptionID string
	previous       *state.EventWorkBinding
}

type sourceRefTriggerWorkBindingChange struct {
	triggerID string
	previous  *state.TriggerWorkBinding
}

type sourceRefWorkPolicyChange struct {
	name     string
	previous *workpolicy.Policy
}

func sourceRefManifestNeedsRollback(staged sourceRefManifestStaged) bool {
	return staged.cronIntent != nil || staged.scalingChanged || staged.retryPolicyChanged || staged.lifecycleChanged || len(staged.edgeRuleChanges) > 0 ||
		len(staged.cronIDs) > 0 || len(staged.triggerIDs) > 0 || len(staged.triggerWorkChanges) > 0 ||
		len(staged.eventSubscriptionIDs) > 0 || len(staged.eventWorkChanges) > 0 || len(staged.eventRetryChanges) > 0 || len(staged.eventVersionChanges) > 0 ||
		len(staged.workPolicyChanges) > 0 || len(staged.bindingIDs) > 0 || len(staged.queueBindingChanges) > 0 ||
		len(staged.eventSubscriptionsEnabled) > 0
}

// loadSourceRefManifest reads the root manifest from the already validated
// source archive. A workload-local manifest is preferred for monorepos, with
// the repository root as a fallback for the common single-manifest layout.
func loadSourceRefManifest(sourcePath string, app state.App, plan api.Plan, allowed manifestAgents) (*gregalemanifest.Manifest, *api.Problem) {
	b, name, found, err := readSourceRefManifestBytes(sourcePath, app.RootDir)
	if err != nil {
		return nil, api.NewProblem(http.StatusBadRequest, api.CodeSourceInvalid, "Bad source", err.Error())
	}
	if !found {
		return nil, nil
	}
	var m *gregalemanifest.Manifest
	if strings.HasSuffix(name, "gregale.toml") {
		m, err = gregalemanifest.ParseTOMLBytes(b)
	} else {
		m, err = gregalemanifest.ParseBytes(b)
	}
	if err != nil {
		return nil, api.NewProblem(http.StatusUnprocessableEntity, CodeAppManifestInvalid, "Invalid manifest", err.Error())
	}
	if m == nil {
		return nil, nil
	}
	if prob := validateManifestAgainstPlan(m, plan, allowed); prob != nil {
		return nil, prob
	}
	if err := m.ValidateForPlan(plan); err != nil {
		return nil, manifestValidationProblem(err)
	}
	if skip, err := m.RepositoryDeployFunctions(app.Type == state.AppTypeFunction); err != nil {
		return nil, api.NewProblem(http.StatusUnprocessableEntity, CodeAppManifestInvalid, "Invalid manifest", err.Error())
	} else if skip {
		return nil, nil
	}
	if err := resolveSourceOperations(sourcePath, name, app.Slug, plan, m); err != nil {
		return nil, api.NewProblem(http.StatusUnprocessableEntity, CodeAppManifestInvalid, "Invalid operation schema", err.Error())
	}
	if err := resolveSourceAgents(sourcePath, name, m); err != nil {
		return nil, api.NewProblem(http.StatusUnprocessableEntity, CodeAppManifestInvalid, "Invalid agent", err.Error())
	}
	return m, nil
}

// loadProjectSourceManifest is loadSourceRefManifest for one workload of a
// project apply, which applies a manifest's app settings but none of its
// triggers. A realtime trigger without an app is refused there instead of
// being dropped.
func loadProjectSourceManifest(sourcePath string, app state.App, plan api.Plan, allowed manifestAgents) (*gregalemanifest.Manifest, *api.Problem) {
	m, problem := loadSourceRefManifest(sourcePath, app, plan, allowed)
	if problem != nil {
		return nil, problem
	}
	if err := m.AppRequiredForRealtimeTriggers(); err != nil {
		return nil, manifestValidationProblem(err)
	}
	return m, nil
}

// applyManifestWorkloads carries manifest companions and primary-workload
// startup gates into the deployment request shared by source deploy paths.
// The bool reports whether the caller must rebuild its deployment row after
// applying the manifest fields.
func (s *server) applyManifestWorkloads(
	req *api.CreateDeploymentRequest,
	manifest *gregalemanifest.Manifest,
	acct state.Account,
	limits api.Limits,
) (*api.CreateDeploymentOverrides, bool, *api.Problem) {
	if manifest == nil {
		return nil, false, nil
	}
	if problem := s.manifestSettingsProblem(acct, manifest); problem != nil {
		return nil, false, problem
	}
	dependencies := manifest.MainWorkloadDependencies()
	readiness := manifestReadinessProbe(manifest)
	if len(manifest.Companions) == 0 && len(manifest.Extensions) == 0 && len(dependencies) == 0 && readiness == nil {
		return nil, false, nil
	}
	if problem := req.NormalizeCompanions(); problem != nil {
		return nil, false, problem
	}
	if len(manifest.Companions) > 0 || len(manifest.Extensions) > 0 {
		sidecars, err := manifest.ToSidecars()
		if err != nil {
			return nil, false, api.NewProblem(http.StatusUnprocessableEntity, CodeAppManifestInvalid, "Invalid manifest", err.Error())
		}
		if len(req.Sidecars) == 0 {
			req.Sidecars = sidecars
		}
	}
	if len(dependencies) > 0 {
		if req.Overrides == nil {
			req.Overrides = &api.CreateDeploymentOverrides{}
		}
		req.Overrides.MainDependsOn = dependencies
	}
	// gregale.yaml hosting.readiness_probe; a request override wins for that
	// one deployment.
	if readiness != nil && (req.Overrides == nil || req.Overrides.ReadinessProbe == nil) {
		if req.Overrides == nil {
			req.Overrides = &api.CreateDeploymentOverrides{}
		}
		probe := *readiness
		if readiness.GRPC != nil {
			grpc := *readiness.GRPC
			probe.GRPC = &grpc
		}
		req.Overrides.ReadinessProbe = &probe
	}
	overrides, problem := validateOverrides(req, limits, acct.Plan)
	if problem != nil {
		return nil, false, problem
	}
	if problem := s.validateAndPlanSidecars(req, acct, limits); problem != nil {
		return nil, false, problem
	}
	return overrides, true, nil
}

// resolveSourceReleaseCommand applies the declaration precedence for source
// deployments: an explicit gregale.yaml release.command wins, otherwise the
// selected source root's Procfile release: process is used. Both forms are
// stored as a single shell command, matching Heroku's Procfile semantics.
// A source that declares neither keeps the release command its project's
// Compose file gave the app (ADR-20261102192943).
//
// A deployment that declares one is refused while this installation cannot
// run release commands (releasePhaseOff), rather than failing in imaged after
// its build.
func resolveSourceReleaseCommand(sourcePath string, app state.App, manifest *gregalemanifest.Manifest, releasePhaseOff bool) (deploymentReleaseCommand, *api.Problem) {
	resolved, problem := resolveSourceReleaseDeclaration(sourcePath, app, manifest)
	if problem == nil && releasePhaseOff && len(resolved.command) > 0 {
		return deploymentReleaseCommand{}, releasePhaseOffProblem()
	}
	return resolved, problem
}

// releasePhaseOffProblem refuses a deployment that declares a release command
// while FAAS_RELEASE_PHASE_ENABLED is off on apid: imaged would fail it after
// the build with the same code.
func releasePhaseOffProblem() *api.Problem {
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeReleasePhaseUnavailable, "Release commands unavailable",
		"This deployment declares a release command (gregale.yaml release.command, a Procfile release: process, or its project's Compose file), "+
			"but release commands are not available on this Gregale installation yet. Remove the declaration and run the command from the app or a machine you control.")
}

// resolveSourceReleaseDeclaration refuses a release command on a function
// app: release tasks run the deployment's container image, and a function
// deployment has none, so imaged retried "app task deployment artifact is
// unavailable" until the deploy was cancelled (Hunt 33 H33-54).
func resolveSourceReleaseDeclaration(sourcePath string, app state.App, manifest *gregalemanifest.Manifest) (deploymentReleaseCommand, *api.Problem) {
	resolved, problem := declaredSourceReleaseCommand(sourcePath, app, manifest)
	if problem == nil && len(resolved.command) > 0 && app.Type == state.AppTypeFunction {
		return deploymentReleaseCommand{}, functionReleaseCommandProblem()
	}
	return resolved, problem
}

func functionReleaseCommandProblem() *api.Problem {
	return api.NewProblem(http.StatusUnprocessableEntity, CodeAppManifestInvalid, "Release commands need an app",
		"This function app declares a release command (gregale.yaml release.command, a Procfile release: process, or its project's Compose file). "+
			"Release commands run in an app's container image, which a function deployment does not have. "+
			"Remove the declaration and run it from an app (type: app) in the same project: give that app a migration binding "+
			"(gregale postgres attach <database> <app> --access migration) and declare release.command there, "+
			"or open psql through it with gregale postgres connect <database> --app <app> --access migration.")
}

func declaredSourceReleaseCommand(sourcePath string, app state.App, manifest *gregalemanifest.Manifest) (deploymentReleaseCommand, *api.Problem) {
	if manifest != nil && manifest.Release != nil && manifest.Release.Command != "" {
		return validateDeploymentReleaseCommand(manifest.Release.Command)
	}
	body, found, err := readSourceRefProcfileBytes(sourcePath, app.RootDir)
	if err != nil {
		return deploymentReleaseCommand{}, api.NewProblem(http.StatusBadRequest, api.CodeSourceInvalid, "Bad source", err.Error())
	}
	if !found {
		return projectReleaseCommand(app), nil
	}
	command, ok, err := reposcan.ParseProcfileReleaseCommand(body)
	if err != nil {
		return deploymentReleaseCommand{}, api.NewProblem(http.StatusUnprocessableEntity, CodeAppManifestInvalid, "Invalid Procfile", "release: "+err.Error())
	}
	if !ok {
		return projectReleaseCommand(app), nil
	}
	return validateDeploymentReleaseCommand(command)
}

// projectReleaseCommand is the release command a project's Compose file gave
// app: the command of the service it waits for to complete.
func projectReleaseCommand(app state.App) deploymentReleaseCommand {
	if len(app.Manifest.ProjectReleaseCommand) == 0 {
		return deploymentReleaseCommand{}
	}
	return deploymentReleaseCommand{
		command: append([]string(nil), app.Manifest.ProjectReleaseCommand...),
		shell:   app.Manifest.ProjectReleaseCommandShell,
	}
}

func validateDeploymentReleaseCommand(command string) (deploymentReleaseCommand, *api.Problem) {
	resolved, problem := (api.CreateAppTaskRequest{
		Command:      []string{command},
		CommandShell: true,
	}).Resolve()
	if problem != nil {
		return deploymentReleaseCommand{}, api.NewProblem(http.StatusUnprocessableEntity, CodeAppManifestInvalid, "Invalid release command", problem.Detail)
	}
	return deploymentReleaseCommand{command: resolved.Command, shell: resolved.CommandShell}, nil
}

func readSourceRefProcfileBytes(sourcePath, sourceRoot string) ([]byte, bool, error) {
	b, _, found, err := readSourceRefArchiveFileBytes(sourcePath, sourceRoot, []string{"Procfile"}, sourceRefManifestMaxBytes, "Procfile")
	return b, found, err
}

func readSourceRefManifestBytes(sourcePath, sourceRoot string) ([]byte, string, bool, error) {
	return readSourceRefArchiveFileBytes(sourcePath, sourceRoot,
		[]string{"gregale.yaml", "gregale.yml", "gregale.toml"}, sourceRefManifestMaxBytes, "manifest")
}

func readSourceRefArchiveFileBytes(sourcePath, sourceRoot string, names []string, maxBytes int64, label string) ([]byte, string, bool, error) {
	return readSourceRefArchiveFile(sourcePath, sourceRoot, names, maxBytes, label, false)
}

func readSourceRefArchiveFile(sourcePath, sourceRoot string, names []string, maxBytes int64, label string, strict bool) ([]byte, string, bool, error) {
	candidates, err := sourceRefManifestCandidates(sourcePath, sourceRoot)
	if err != nil {
		return nil, "", false, err
	}
	wanted := make(map[string]int, len(candidates)*len(names))
	for i, candidate := range candidates {
		prefix := ""
		if candidate != "" {
			prefix = candidate + "/"
		}
		for j, name := range names {
			wanted[prefix+name] = i*len(names) + j + 1
		}
	}
	f, err := openSpoolFile(sourcePath)
	if err != nil {
		return nil, "", false, err
	}
	defer func() { _ = f.Close() }()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, "", false, fmt.Errorf("open source archive: %w", err)
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	var best []byte
	var bestName string
	bestRank := 0
	seen := make(map[string]bool)
	for {
		hdr, nextErr := tr.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return nil, "", false, fmt.Errorf("read source archive: %w", nextErr)
		}
		name := strings.TrimSuffix(tarball.TrimLeadingDotSlash(hdr.Name), "/")
		rank, ok := wanted[name]
		if !ok {
			continue
		}
		if strict && (seen[name] || hdr.Typeflag != tar.TypeReg) {
			return nil, "", false, fmt.Errorf("%s must be a single regular file", label)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if strict {
			seen[name] = true
		}
		if hdr.Size > maxBytes {
			return nil, "", false, fmt.Errorf("%s %q exceeds %d bytes", label, name, maxBytes)
		}
		contents, readErr := io.ReadAll(io.LimitReader(tr, maxBytes+1))
		if readErr != nil {
			return nil, "", false, fmt.Errorf("read %s %q: %w", label, name, readErr)
		}
		if int64(len(contents)) > maxBytes {
			return nil, "", false, fmt.Errorf("%s %q exceeds %d bytes", label, name, maxBytes)
		}
		if best == nil || rank < bestRank {
			best, bestName, bestRank = contents, name, rank
		}
	}
	return best, bestName, best != nil, nil
}

func sourceRefManifestCandidates(sourcePath, sourceRoot string) ([]string, error) {
	prefix, err := tarball.RootPrefix(sourcePath)
	if err != nil {
		return nil, err
	}
	selected, err := tarball.ResolveSourceRoot(sourcePath, sourceRoot)
	if err != nil {
		return nil, err
	}
	roots := make([]string, 0, 2)
	for _, root := range []string{selected, prefix} {
		root = strings.Trim(path.Clean(root), "/")
		if root == "." {
			root = ""
		}
		seen := false
		for _, existing := range roots {
			if existing == root {
				seen = true
				break
			}
		}
		if !seen {
			roots = append(roots, root)
		}
	}
	if len(roots) == 0 {
		roots = append(roots, "")
	}
	return roots, nil
}

// applySourceRefManifest applies only declarations for the target app. It
// follows the same per-kind validators and quota-checked store methods used by
// the public trigger endpoints, while deduplicating declarations already
// present on the app. The caller compensates the returned rows if enqueueing
// the deployment fails.
func (s *server) applySourceRefManifest(ctx context.Context, acct state.Account, app state.App, m *gregalemanifest.Manifest, deploymentScope string, applyTriggers bool) (sourceRefManifestStaged, *api.Problem) {
	staged := sourceRefManifestStaged{accountID: acct.ID, appID: app.ID}
	if m == nil {
		return staged, nil
	}
	if _, lifecycle := m.LifecycleRequest(); lifecycle || m.RetryPolicy != nil || m.ScalingPolicyRequest() != nil {
		baseline, err := s.store.LatestDeployment(ctx, app.ID)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			return staged, api.ErrCapacity("could not read deployment before manifest settings")
		}
		staged.baselineDeploymentID = baseline.ID
	}
	if hold, held := heldSourceDeployFrom(ctx); held {
		if problem := s.heldManifestMetadataProblem(ctx, acct, app, m, hold); problem != nil {
			return staged, problem
		}
	}
	if problem := s.applyManifestLabels(ctx, acct, app, m.Labels); problem != nil {
		return staged, problem
	}
	if problem := s.applyManifestProtection(ctx, acct, app, m.Protection); problem != nil {
		return staged, problem
	}
	if !s.operation.OperationDefinitionsAdmission(acct.ID, app.ID, deploymentScope, sourceOperationSpecs(m)) {
		return staged, api.ErrCapacity("new operation admission is disabled for this preview cohort")
	}
	resolved, problem := s.resolveManifestPostgresBindings(ctx, acct, m, []string{app.Slug}, deploymentScope)
	if problem != nil {
		return staged, problem
	}
	if hold, held := heldSourceDeployFrom(ctx); held && createsManagedPostgres(resolved) {
		// A created database is never removed implicitly, so a held deploy is
		// refused before one exists.
		return staged, api.ErrHeldDeployChangesSettings(app.Slug, hold.environment.Slug, []string{"databases"})
	}
	bindingIDs, problem := s.bindResolvedManagedPostgresBindings(ctx, acct, resolved, []state.App{app})
	if problem != nil {
		return staged, problem
	}
	staged.bindingIDs = bindingIDs
	if problem := s.applySourceManifestSettings(ctx, acct, app, m, deploymentScope, &staged); problem != nil {
		return staged, problem
	}
	if ctx.Value(deferPostgresQueueBindingsKey{}) != true {
		if problem := s.applySourceRefQueueBindings(ctx, acct, app, m.QueueBindings, deploymentScope, &staged); problem != nil {
			return staged, problem
		}
	}
	if len(m.WorkPolicies) > 0 {
		policyStore, ok := s.store.(state.AppWorkPolicyStore)
		if !ok {
			return staged, api.ErrCapacity("work policies are unavailable")
		}
		current, err := policyStore.ListAppWorkPolicies(ctx, app.ID)
		if err != nil {
			return staged, api.ErrCapacity("could not list app work policies")
		}
		byName := make(map[string]workpolicy.Policy, len(current))
		for _, record := range current {
			byName[record.Policy.Name] = record.Policy
		}
		for _, declaration := range m.WorkPolicies {
			if declaration.App != "" && declaration.App != app.Slug {
				continue
			}
			desired := declaration.ToPolicy()
			previous, exists := byName[desired.Name]
			if exists && previous == desired {
				continue
			}
			if _, err := policyStore.UpsertAppWorkPolicy(ctx, acct.ID, app.ID, desired); err != nil {
				return staged, api.NewProblem(http.StatusUnprocessableEntity, CodeAppManifestInvalid,
					"Invalid manifest", fmt.Sprintf("work policy %q could not be applied: %v", desired.Name, err))
			}
			change := sourceRefWorkPolicyChange{name: desired.Name}
			if exists {
				change.previous = &previous
			}
			staged.workPolicyChanges = append(staged.workPolicyChanges, change)
			byName[desired.Name] = desired
		}
	}
	if !applyTriggers {
		return staged, nil
	}
	if len(m.Triggers) == 0 && len(m.EventTriggers) == 0 {
		if sourceManifestReconcilesEvents(ctx) {
			if problem := s.applySourceRefEventTriggers(ctx, acct, app, m, deploymentScope, &staged); problem != nil {
				return staged, problem
			}
		}
		if m.AsyncRoutes != nil {
			if problem := s.applySourceRefManifestAsyncRoutes(ctx, acct, app, m.AsyncRoutes, &staged); problem != nil {
				return staged, problem
			}
		}
		if m.Routes != nil {
			if problem := s.applySourceRefManifestPathRoutes(ctx, acct, app, m.Routes, &staged); problem != nil {
				return staged, problem
			}
		}
		return staged, nil
	}
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok {
		return staged, api.ErrPlanTriggersNotAllowed(acct.Plan)
	}
	crons, err := s.store.ListCronsForApp(ctx, app.ID)
	if err != nil {
		return staged, api.ErrCapacity("could not list app crons")
	}
	triggers, err := s.store.ListTriggersForApp(ctx, app.ID)
	if err != nil {
		return staged, api.ErrCapacity("could not list app triggers")
	}
	cronKeys := make(map[string]struct{}, len(crons))
	for _, cron := range crons {
		if len(cron.Command) > 0 {
			continue
		}
		cronKeys[cron.Schedule+"\x00"+cron.Path] = struct{}{}
	}
	triggerKeys := make(map[string]sqlc.Trigger, len(triggers))
	for _, trigger := range triggers {
		triggerKeys[trigger.Kind+"\x00"+trigger.Slug] = trigger
	}
	deferredCrons, _ := ctx.Value(sourceManifestSkipCronsKey{}).(bool)
	if store, ok := s.store.(state.PreparedDeploymentCronStore); ok {
		var err error
		prepared, checkErr := store.PreparedDeploymentCrons(ctx, app.ID)
		err = checkErr
		deferredCrons = deferredCrons || prepared
		if err != nil {
			return staged, api.ErrCapacity("could not check pending deployment crons")
		}
	}
	for _, declaration := range m.Triggers {
		if !declaration.Targets(app.Slug) {
			continue
		}
		if declaration.Kind == gregalemanifest.TriggerKindCron {
			if deferredCrons {
				continue
			}
			key := declaration.Schedule + "\x00" + declaration.Path
			if _, exists := cronKeys[key]; exists {
				continue
			}
			if limits.CronLimitPerApp == 0 {
				return staged, acct.NamePlanOwner(api.ErrPlanCronsNotAllowed(acct.Plan))
			}
			if problem := state.CronFrequencyProblem(acct.Plan, limits, declaration.Schedule); problem != nil {
				return staged, acct.NamePlanOwner(problem)
			}
			if problem := api.ValidateCronPath(declaration.Path); problem != nil {
				return staged, problem
			}
			cron, createErr := s.store.CreateCronIfUnderQuota(ctx, app.ID, declaration.Schedule, declaration.Path, declaration.IsEnabled(), limits)
			if createErr != nil {
				return staged, sourceRefManifestStoreProblem(createErr, acct, true)
			}
			staged.cronIDs = append(staged.cronIDs, cron.ID)
			cronKeys[key] = struct{}{}
			_ = s.notif.Notify(ctx, db.NotifyCronChanged, `{"kind":"created","app_id":"`+app.ID+`"}`)
			s.audit.Emit(ctx, "cron.created", &acct.ID, map[string]any{
				"cron_id": cron.ID, "app_id": app.ID, "schedule": cron.Schedule,
				"path": cron.Path, "enabled": cron.Enabled, "source": "deploy.source_ref",
			})
			continue
		}
		kind := api.TriggerKind(declaration.Kind)
		if !acct.Plan.AllowsTriggerKind(kind) {
			return staged, api.ErrTriggerKindNotAllowed(acct.Plan, kind)
		}
		key := string(kind) + "\x00" + declaration.Slug
		if existing, exists := triggerKeys[key]; exists {
			if declaration.WorkPolicy != "" {
				bindings, ok := s.store.(state.TriggerWorkBindingStore)
				if !ok {
					return staged, api.ErrCapacity("trigger work bindings unavailable")
				}
				id := uuidFromPgtype(existing.ID).String()
				previous, err := bindings.TriggerWorkBindingByID(ctx, id)
				if err != nil {
					return staged, api.ErrCapacity("could not read trigger work binding")
				}
				if previous == nil || previous.PolicyName != declaration.WorkPolicy ||
					previous.KeySelector != declaration.WorkKey || previous.FairnessSelector != declaration.WorkFairnessKey {
					if _, err := bindings.SetTriggerWorkBinding(ctx, app.ID, id, declaration.WorkPolicy,
						declaration.WorkKey, declaration.WorkFairnessKey); err != nil {
						return staged, sourceRefManifestStoreProblem(err, acct, false)
					}
					staged.triggerWorkChanges = append(staged.triggerWorkChanges,
						sourceRefTriggerWorkBindingChange{triggerID: id, previous: previous})
				}
			}
			continue
		}
		createReq := api.CreateTriggerRequest{
			Kind: kind, Slug: declaration.Slug, Config: marshalConfig(declaration.Config),
			RetryPolicy:          retryPolicyDTOFromManifest(declaration.RetryPolicy),
			BatchSizeMax:         positiveIntPointer(declaration.BatchSizeMax),
			BatchWindowMs:        positiveIntPointer(declaration.BatchWindowMs),
			MaxAttempts:          positiveIntPointer(declaration.MaxAttempts),
			PayloadMaxBytes:      positiveIntPointer(declaration.PayloadMaxBytes),
			BrokerPoisonStrategy: nonEmptyStringPointer(declaration.BrokerPoisonStrategy),
			Delivery:             nonEmptyStringPointer(declaration.Delivery),
		}
		if problem := applyTriggerRetryPolicy(&createReq); problem != nil {
			return staged, problem
		}
		delivery, deliveryProblem := s.requestedTriggerDelivery(appFlagSubject(acct, app), kind, createReq.Delivery)
		if deliveryProblem != nil {
			return staged, deliveryProblem
		}
		realtimeCfg, problem := s.prepareSourceRefRealtimeTrigger(ctx, acct, app, &createReq)
		if problem != nil {
			return staged, problem
		}
		filter, problem := triggerinput.Filter(kind, declaration.FilterCriteria.API())
		if problem != nil {
			return staged, problem
		}
		bsm, bwm, attempts, payload, poison, capProblem := enforceCreateTriggerCaps(&createReq, acct.Plan, limits)
		if capProblem != nil {
			return staged, capProblem
		}
		if realtimeCfg != nil { // the bound group owns attempts (ADR-1322)
			bsm, attempts = managedrealtime.RealtimeTriggerBatchSize(delivery, createReq.BatchSizeMax), 1
		}
		sealed, sealProblem := sealTriggerConfig(kind, createReq.Config)
		if sealProblem != nil {
			return staged, sealProblem
		}
		enableAtCreate := declaration.IsEnabled() && declaration.WorkPolicy == "" && realtimeCfg == nil
		initialEnabled := enableAtCreate && delivery == api.TriggerDeliveryRecord
		created, createErr := s.store.CreateTriggerIfUnderQuota(ctx, app.ID, string(kind), declaration.Slug, initialEnabled && filter == nil, sealed, triggerSourceForConfig(kind, sealed), bsm, bwm, attempts, payload, poison, limits)
		if createErr != nil {
			return staged, sourceRefTriggerProblem(createErr, acct)
		}
		// A filter that cannot be stored deletes the trigger, so it is not staged.
		if created, problem = s.applyTriggerFilter(ctx, created, filter, initialEnabled); problem != nil {
			return staged, problem
		}
		if delivery != api.TriggerDeliveryRecord {
			// A failed switch deletes the trigger, so it is not staged.
			var problem *api.Problem
			if created, problem = s.applyTriggerDelivery(ctx, created, delivery, enableAtCreate); problem != nil {
				return staged, problem
			}
		}
		if realtimeCfg != nil {
			// A failed bind deletes the trigger, so it is not staged.
			var problem *api.Problem
			if created, problem = s.bindRealtimeTrigger(ctx, acct, created, *realtimeCfg, declaration.IsEnabled() && declaration.WorkPolicy == ""); problem != nil {
				return staged, problem
			}
		}
		id := uuidFromPgtype(created.ID).String()
		staged.triggerIDs = append(staged.triggerIDs, id)
		if declaration.WorkPolicy != "" {
			bindings, ok := s.store.(state.TriggerWorkBindingStore)
			if !ok {
				return staged, api.ErrCapacity("trigger work bindings unavailable")
			}
			if _, err := bindings.SetTriggerWorkBinding(ctx, app.ID, id, declaration.WorkPolicy,
				declaration.WorkKey, declaration.WorkFairnessKey); err != nil {
				return staged, sourceRefManifestStoreProblem(err, acct, false)
			}
			if declaration.IsEnabled() {
				enabled := true
				if _, err := s.store.UpdateTrigger(ctx, id, &enabled, nil, nil, nil, nil, nil, nil, nil, nil); err != nil {
					return staged, sourceRefTriggerProblem(err, acct)
				}
			}
		}
		triggerKeys[key] = created
		_ = s.notif.Notify(ctx, db.NotifyTriggerChanged, notifyTriggerChangedJSON("created", uuidFromPgtype(created.AppID).String(), id))
		s.audit.Emit(ctx, "trigger.created", &acct.ID, map[string]any{
			"trigger_id": id, "app_id": app.ID, "kind": kind, "slug": declaration.Slug,
			"enabled": declaration.IsEnabled(), "source": "deploy.source_ref",
		})
	}
	if len(m.EventTriggers) > 0 || sourceManifestReconcilesEvents(ctx) {
		if problem := s.applySourceRefEventTriggers(ctx, acct, app, m, deploymentScope, &staged); problem != nil {
			return staged, problem
		}
	}
	if m.AsyncRoutes != nil {
		if problem := s.applySourceRefManifestAsyncRoutes(ctx, acct, app, m.AsyncRoutes, &staged); problem != nil {
			return staged, problem
		}
	}
	if m.Routes != nil {
		if problem := s.applySourceRefManifestPathRoutes(ctx, acct, app, m.Routes, &staged); problem != nil {
			return staged, problem
		}
	}
	return staged, nil
}

func eventSubscriptionManifestKey(source, typ string, filter json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(filter)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		trimmed = []byte("{}")
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return "", err
	}
	canonical, err := json.Marshal(value)
	if err != nil {
		return "", err
	}
	return strings.Join([]string{source, typ, string(canonical)}, "\x00"), nil
}

// applySourceRefEventTriggers stages a production release set or applies a direct batch.
func (s *server) applySourceRefEventTriggers(ctx context.Context, acct state.Account, app state.App, m *gregalemanifest.Manifest, deploymentScope string, staged *sourceRefManifestStaged) *api.Problem {
	if state.IsProductionScope(deploymentScope) && sourceManifestReconcilesEvents(ctx) {
		return s.stageReleaseEventSubscriptions(ctx, acct, app, m, staged, false)
	}
	if skip, _ := ctx.Value(sourceManifestSkipEventsKey{}).(bool); skip {
		return nil
	}
	eventStore, ok := s.store.(state.EventSubscriptionStore)
	if !ok {
		if len(m.EventTriggers) == 0 {
			return nil
		}
		return api.ErrCapacity("event subscriptions are unavailable")
	}
	// A deploy installs into its own environment (ADR-20261104120000): a
	// stage's subscriptions receive the stage's events, never production's.
	scope := state.NormalizeCronDeploymentScope(deploymentScope)
	if app.ProjectID == "" {
		// A project-less app's legacy deployment scopes are not
		// environments; its subscriptions stay app-wide, as before.
		scope = ""
	}
	scoped, ok := s.store.(state.EventSubscriptionScopeStore)
	if !ok && scope != "" {
		return api.ErrCapacity("environment event subscriptions are unavailable")
	}
	workBindings, ok := s.store.(state.EventWorkBindingStore)
	if !ok {
		return api.ErrCapacity("event work bindings are unavailable")
	}
	subscriptions, err := eventStore.ListEventSubscriptionsForApp(ctx, app.ID)
	if err != nil {
		return api.ErrCapacity("could not list app event subscriptions")
	}
	subscriptionKeys := make(map[string]state.EventSubscription, len(subscriptions))
	ids := make([]string, 0, len(subscriptions))
	for _, subscription := range subscriptions {
		if subscription.DeploymentScope != scope {
			continue
		}
		key, keyErr := eventSubscriptionManifestKey(subscription.Source, subscription.Type, subscription.Filter)
		if keyErr == nil {
			subscriptionKeys[key] = subscription
			ids = append(ids, subscription.ID)
		}
	}
	bindingByID, err := workBindings.EventWorkBindingsByIDs(ctx, ids)
	if err != nil {
		return api.ErrCapacity("could not list event work bindings")
	}
	for _, declaration := range m.EventTriggers {
		if declaration.App != "" && declaration.App != app.Slug {
			continue
		}
		subscription, convertErr := declaration.AsSubscription(acct.ID)
		if convertErr != nil {
			return manifestValidationProblem(convertErr)
		}
		// Work policies are the app's production configuration; a stage's
		// event deliveries run as plain stage invocations for now.
		if scope != "" && (declaration.WorkPolicy != "" || declaration.Ordered) {
			return api.NewProblem(http.StatusUnprocessableEntity, CodeAppManifestInvalid, "Invalid manifest",
				"triggers.event work_policy and ordered are not yet available in environment "+scope+"; deploy them to production")
		}
		key, keyErr := eventSubscriptionManifestKey(subscription.Source, subscription.Type, subscription.Filter)
		if keyErr != nil {
			return api.NewProblem(http.StatusUnprocessableEntity, CodeAppManifestInvalid, "Invalid manifest", keyErr.Error())
		}
		row, exists := subscriptionKeys[key]
		createdHere := false
		// A declaration the app declares again re-enables its disabled row
		// (ADR-20261031130000); the upsert sets enabled.
		if !exists || !row.Enabled {
			wasDisabled := exists && !row.Enabled
			var inserted bool
			if scope == "" {
				row, inserted, err = eventStore.UpsertEventSubscription(ctx, acct.ID, app.ID, subscription.Source, subscription.Type, subscription.Filter)
			} else {
				row, inserted, err = scoped.UpsertEventSubscriptionInScope(ctx, acct.ID, app.ID, scope, subscription.Source, subscription.Type, subscription.Filter)
				if errors.Is(err, state.ErrConflict) || errors.Is(err, state.ErrInvalidArgument) {
					return api.NewProblem(http.StatusUnprocessableEntity, CodeAppManifestInvalid, "Invalid manifest",
						"environment "+scope+" does not exist in the app's project")
				}
			}
			if err != nil {
				return sourceRefEventSubscriptionProblem(err)
			}
			if wasDisabled {
				staged.eventSubscriptionsEnabled = append(staged.eventSubscriptionsEnabled, sourceRefEventSubscriptionToggle{row.ID, row.AccountID})
			}
			if inserted {
				createdHere = true
				staged.eventSubscriptionIDs = append(staged.eventSubscriptionIDs, row.ID)
				_ = s.notif.Notify(ctx, db.NotifyEventSubscriptionChanged,
					fmt.Sprintf(`{"kind":"created","app_id":"%s","subscription_id":"%s"}`, app.ID, row.ID))
				s.audit.Emit(ctx, "event.subscription.created", &acct.ID, map[string]any{
					"subscription_id": row.ID, "app_id": app.ID, "source": subscription.Source,
					"type": subscription.Type, "source_ref": true,
				})
			}
		}
		if problem := s.applySourceRefEventRetry(ctx, acct.ID, app.ID, row, declaration, createdHere, staged); problem != nil {
			return problem
		}
		if policy, _ := declaration.RoutingRetryPolicy(); policy != nil {
			row.RoutingRetryPolicy = policy
		} else {
			row.RoutingRetryPolicy = nil
		}
		if problem := s.applySourceRefEventVersions(ctx, acct.ID, app.ID, row, declaration, createdHere, staged); problem != nil {
			return problem
		}
		row.SchemaVersions, _ = api.NormalizeEventSchemaVersions(declaration.SchemaVersions)
		subscriptionKeys[key] = row
		previous := bindingByID[row.ID]
		previousAction := previous.Action
		if previousAction == "" {
			previousAction = state.EventWorkInvoke
		}
		if previous.PolicyName == declaration.WorkPolicy && previous.KeySelector == declaration.WorkKey &&
			previous.FairnessSelector == declaration.WorkFairnessKey &&
			previousAction == declaration.EffectiveWorkAction() && previous.Ordered == declaration.Ordered {
			continue
		}
		old, bindingErr := workBindings.SetEventWorkBinding(ctx, app.ID, row.ID, declaration.WorkPolicy,
			declaration.WorkKey, state.EventWorkBindingOptions{
				Action: declaration.EffectiveWorkAction(), FairnessSelector: declaration.WorkFairnessKey, Ordered: declaration.Ordered})
		if bindingErr != nil {
			return api.NewProblem(http.StatusUnprocessableEntity, CodeAppManifestInvalid,
				"Invalid manifest", "event work policy must exist on the target app")
		}
		if !createdHere {
			staged.eventWorkChanges = append(staged.eventWorkChanges,
				sourceRefEventWorkBindingChange{subscriptionID: row.ID, previous: old})
		}
		bindingByID[row.ID] = state.EventWorkBinding{SubscriptionID: row.ID,
			AppID: app.ID, PolicyName: declaration.WorkPolicy, KeySelector: declaration.WorkKey,
			FairnessSelector: declaration.WorkFairnessKey,
			Action:           declaration.EffectiveWorkAction(), Ordered: declaration.Ordered}
	}
	return s.checkSourceRefEventSubscriptionQuota(ctx, acct, app, staged)
}

// manifestEventTriggersNameKnownApps reports whether every event_triggers
// entry that names another app names one that exists in the app's account.
// A manifest still naming an app by a slug it was renamed from would declare
// nothing for it; recording that as the app's whole set would disable every
// subscription it has once the release is live, so such a deploy leaves the live set alone.
func (s *server) manifestEventTriggersNameKnownApps(ctx context.Context, app state.App, m *gregalemanifest.Manifest) bool {
	for _, declaration := range m.EventTriggers {
		if declaration.App == "" || declaration.App == app.Slug {
			continue
		}
		other, err := s.store.AppBySlug(ctx, declaration.App)
		if err != nil || other.AccountID != app.AccountID || other.Status == state.AppDeleted {
			s.log.Warn("manifest event_triggers name an unknown app; event subscriptions are unchanged",
				"app_id", app.ID, "named_app", declaration.App)
			return false
		}
	}
	return true
}

// A direct batch apply is checked against the enabled set after its writes.
// Only a batch that adds or enables a subscription can increase quota usage.
func (s *server) checkSourceRefEventSubscriptionQuota(ctx context.Context, acct state.Account, app state.App, staged *sourceRefManifestStaged) *api.Problem {
	if len(staged.eventSubscriptionIDs) == 0 && len(staged.eventSubscriptionsEnabled) == 0 {
		return nil
	}
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok {
		return nil
	}
	counter, ok := s.store.(state.EventSubscriptionReconcileStore)
	if !ok {
		return api.ErrCapacity("event subscription counts are unavailable")
	}
	perApp, perAccount, err := counter.EventSubscriptionQuotaCounts(ctx, app.ID)
	if err != nil {
		return api.ErrCapacity("could not count event subscriptions")
	}
	if perApp > limits.EventSubscriptionsPerApp {
		return api.ErrPlanEventSubscriptionQuota(acct.Plan, api.PlanQuotaScopeApp, limits.EventSubscriptionsPerApp, perApp)
	}
	if perAccount > limits.EventSubscriptionsPerAccount {
		return api.ErrPlanEventSubscriptionQuota(acct.Plan, api.PlanQuotaScopeAccount, limits.EventSubscriptionsPerAccount, perAccount)
	}
	return nil
}

// manifestValidationProblem maps a manifest validation error to its problem:
// an event filter over its size or depth cap is a limit problem with the
// limit and observed value, anything else is app_manifest_invalid.
func manifestValidationProblem(err error) *api.Problem {
	if problem := eventFilterBoundProblem(err); problem != nil {
		return problem
	}
	return api.NewProblem(http.StatusUnprocessableEntity, CodeAppManifestInvalid, "Invalid manifest", err.Error())
}

// eventFilterBoundProblem returns the limit problem for an event filter over
// its cap (events hunt #9), or nil when err is not one.
func eventFilterBoundProblem(err error) *api.Problem {
	var bound *eventfilter.BoundError
	if !errors.As(err, &bound) {
		return nil
	}
	if bound.Bound == eventfilter.BoundDepth {
		return api.ErrEventSubscriptionFilterTooDeep("event trigger filter", bound.Limit, bound.Observed)
	}
	return api.ErrEventSubscriptionFilterTooLarge("event trigger filter", bound.Limit, bound.Observed)
}

func sourceRefEventSubscriptionProblem(err error) *api.Problem {
	if problem := eventFilterBoundProblem(err); problem != nil {
		return problem
	}
	if errors.Is(err, state.ErrNotFound) {
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such app")
	}
	return api.ErrCapacity("could not apply manifest event subscription")
}

// applySourceManifestSettings applies a gregale.yaml's app settings: its retry
// policy, its scaling policy and its lifecycle block (after_restore,
// before_checkpoint, restart policy, timeouts, replicas). Single-app deploys
// apply them through applySourceRefManifest; project applies and GitHub
// deploys apply them per service (ADR-20261104221217), since a project
// service's own gregale.yaml was otherwise ignored. staged records each change
// so rollbackSourceRefManifest can undo it.
func (s *server) applySourceManifestSettings(ctx context.Context, acct state.Account, app state.App, m *gregalemanifest.Manifest, scope string, staged *sourceRefManifestStaged) *api.Problem {
	if m.RetryPolicy != nil {
		desiredDTO := retryPolicyDTOFromManifest(m.RetryPolicy)
		desired, retryProblem := marshalAppRetryPolicy(desiredDTO)
		if retryProblem != nil {
			return retryProblem
		}
		if !retryPoliciesEqual(app.RetryPolicyJSON, desired) {
			updated, err := s.store.UpdateApp(ctx, app.ID, sourceManifestSettingsParams(*staged, func(current state.App) (state.UpdateAppParams, error) {
				if !retryPoliciesEqual(current.RetryPolicyJSON, app.RetryPolicyJSON) {
					return state.UpdateAppParams{}, state.ErrConflict
				}
				return state.UpdateAppParams{RetryPolicyJSON: &desired, SetRetryPolicy: true}, nil
			}))
			if err != nil {
				return sourceRefRetryPolicyStoreProblem(err)
			}
			staged.retryPolicyChanged = true
			staged.previousRetryPolicy = cloneRetryPolicyJSON(app.RetryPolicyJSON)
			staged.appliedRetryPolicy = cloneRetryPolicyJSON(updated.RetryPolicyJSON)
			if len(staged.appliedRetryPolicy) == 0 {
				staged.appliedRetryPolicy = cloneRetryPolicyJSON(desired)
			}
			_ = s.notif.Notify(ctx, db.NotifyAppChanged,
				fmt.Sprintf(`{"kind":"updated","slug":"%s","app_id":"%s","retry_policy_changed":true}`, app.Slug, app.ID))
		}
	}
	// A worker block's scale applies here too, as the CLI applies it
	// (ADR-20261018101500 amendment 2026-10-27).
	if policy := m.ScalingPolicyRequest(); policy != nil {
		limits, ok := api.LimitsFor(acct.Plan)
		if !ok {
			return api.ErrCapacity("could not resolve account plan limits")
		}
		scalingReq := &api.UpdateAppRequest{ScalingPolicy: policy}
		if lifecycle, ok := m.LifecycleRequest(); ok {
			// The lifecycle step below sets the mode a queue target needs.
			scalingReq.ExecutionMode = lifecycle.ExecutionMode
		}
		if prob := validateUpdateApp(scalingReq, acct, limits, app); prob != nil {
			return prob
		}
		desired := policyPtrFromReq(scalingReq)
		if !scalingPoliciesEqual(app.ScalingPolicy, desired) {
			updated, err := s.store.UpdateApp(ctx, app.ID, sourceManifestSettingsParams(*staged, func(current state.App) (state.UpdateAppParams, error) {
				if !scalingPoliciesEqual(current.ScalingPolicy, app.ScalingPolicy) {
					return state.UpdateAppParams{}, state.ErrConflict
				}
				return state.UpdateAppParams{ScalingPolicy: desired, SetScalingPolicy: true}, nil
			}))
			if err != nil {
				return sourceRefScalingStoreProblem(err)
			}
			staged.scalingChanged = true
			staged.previousScalingPolicy = cloneScalingPolicy(app.ScalingPolicy)
			staged.appliedScalingPolicy = cloneScalingPolicy(updated.ScalingPolicy)
			if staged.appliedScalingPolicy == nil {
				staged.appliedScalingPolicy = cloneScalingPolicy(desired)
			}
			_ = s.notif.Notify(ctx, db.NotifyAppChanged,
				fmt.Sprintf(`{"kind":"updated","slug":"%s","app_id":"%s","scaling_changed":true}`, app.Slug, app.ID))
		}
	}
	if req, ok := m.LifecycleRequest(); ok {
		if problem := s.applySourceRefLifecycle(ctx, acct, app, req, staged); problem != nil {
			return problem
		}
	}
	// Every environment of the app reads the same volumes, so only a
	// production deploy changes them.
	if !reconcileProductionEnvironment(scope) {
		return nil
	}
	return s.applySourceVolumes(ctx, acct, app, m.Volumes, staged)
}

// applyBridgeSourceSettings applies a GitHub deploy's gregale.yaml settings
// for the githubd bridge, which has no server of its own. It returns the app
// as it now is and the undo for a failed enqueue. push names the environment
// the push deploys ("" is production) and who pushed; a function's settings
// follow the environment and are attributed to the pusher.
func (s *server) applyBridgeSourceSettings(ctx context.Context, acct state.Account, app state.App, m *gregalemanifest.Manifest, push sourcePush) (state.App, func(context.Context), *api.Problem) {
	staged := sourceRefManifestStaged{accountID: acct.ID, appID: app.ID}
	baseline, err := s.store.LatestDeployment(ctx, app.ID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return app, func(context.Context) {}, api.ErrCapacity("could not read deployment before manifest settings")
	}
	staged.baselineDeploymentID = baseline.ID
	undo := func(ctx context.Context) {
		if err := s.rollbackSourceRefManifest(ctx, staged); err != nil {
			s.log.Warn("apid: roll back GitHub deploy settings", "app_id", app.ID, "err", err)
		}
	}
	if problem := s.applySourceManifestSettings(ctx, acct, app, m, push.Scope, &staged); problem != nil {
		undo(context.WithoutCancel(ctx))
		return app, func(context.Context) {}, problem
	}
	if changed := heldStagedSettings(staged); push.HeldIn != "" && len(changed) > 0 {
		// A held push's settings would apply before its approval.
		undo(context.WithoutCancel(ctx))
		return app, func(context.Context) {}, api.ErrHeldDeployChangesSettings(app.Slug, push.HeldIn, changed)
	}
	if staged.lifecycleChanged || staged.scalingChanged || staged.retryPolicyChanged {
		if reloaded, err := s.store.AppByID(ctx, app.ID); err == nil {
			app = reloaded
		}
	}
	if m.FunctionSettings != nil {
		updated, problem := s.applySourceFunctionSettings(ctx, acct, app, *m.FunctionSettings, push)
		if problem != nil {
			undo(context.WithoutCancel(ctx))
			return app, func(context.Context) {}, problem
		}
		app = updated
	}
	return app, undo, nil
}

// applySourceRefLifecycle applies a manifest's lifecycle and worker blocks with
// the same validation and merge as PATCH /v1/apps/{slug}, so an API, git or
// tarball deploy honours after_restore and before_checkpoint hooks declared in
// gregale.yaml, as `gregale deploy` already did. It runs before the deployment
// row exists, and imaged bakes the app's hooks into the deployment artifact.
func (s *server) applySourceRefLifecycle(ctx context.Context, acct state.Account, app state.App, req api.UpdateAppRequest, staged *sourceRefManifestStaged) *api.Problem {
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok {
		return api.ErrCapacity("could not resolve account plan limits")
	}
	if prob := validateUpdateApp(&req, acct, limits, app); prob != nil {
		return prob
	}
	if prob := s.afterRestoreBudgetProblem(ctx, acct.ID, app.ID, req.AfterRestore); prob != nil {
		return prob
	}
	if prob := s.executionModeApprovalProblem(ctx, app, &req); prob != nil {
		return prob
	}
	updated, changed := stateManifestForUpdate(app, &req)
	if !changed || reflect.DeepEqual(sourceLifecycleFields(*updated), sourceLifecycleFields(app.Manifest)) {
		return nil
	}
	applied, err := s.store.UpdateApp(ctx, app.ID, sourceManifestSettingsParams(*staged, func(current state.App) (state.UpdateAppParams, error) {
		if !reflect.DeepEqual(sourceLifecycleFields(current.Manifest), sourceLifecycleFields(app.Manifest)) {
			return state.UpdateAppParams{}, state.ErrConflict
		}
		manifest, _ := stateManifestForUpdate(current, &req)
		return state.UpdateAppParams{Manifest: manifest}, nil
	}))
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such app")
		}
		return api.ErrCapacity("could not apply manifest lifecycle")
	}
	staged.lifecycleChanged = true
	staged.previousLifecycle = sourceLifecycleFields(app.Manifest)
	staged.appliedLifecycle = sourceLifecycleFields(applied.Manifest)
	if !reflect.DeepEqual(updated.BeforeCheckpoint, app.Manifest.BeforeCheckpoint) ||
		!reflect.DeepEqual(updated.Profiling, app.Manifest.Profiling) || !reflect.DeepEqual(updated.Tracing, app.Manifest.Tracing) {
		// As PATCH /v1/apps/{slug} does: existing process snapshots were
		// captured with the previous checkpoint setting.
		if _, err := state.InvalidateAppSnapshots(ctx, s.store, app.ID); err != nil {
			return api.ErrCapacity("could not invalidate application snapshots")
		}
	}
	_ = s.notif.Notify(ctx, db.NotifyAppChanged,
		fmt.Sprintf(`{"kind":"updated","slug":"%s","app_id":"%s","lifecycle_changed":true}`, app.Slug, app.ID))
	return nil
}

// rollbackSourceRefLifecycle restores only the fields a lifecycle or worker
// block can set, so a concurrent change to other manifest fields survives.
func (s *server) rollbackSourceRefLifecycle(ctx context.Context, staged sourceRefManifestStaged) error {
	changed, err := s.rollbackSourceManifestSettings(ctx, staged, func(current state.App) (state.UpdateAppParams, error) {
		if !reflect.DeepEqual(sourceLifecycleFields(current.Manifest), staged.appliedLifecycle) {
			return state.UpdateAppParams{}, state.ErrConflict
		}
		restored := current.Manifest
		copySourceLifecycleFields(&restored, staged.previousLifecycle)
		return state.UpdateAppParams{Manifest: &restored}, nil
	})
	if err != nil {
		return fmt.Errorf("rollback manifest lifecycle: %w", err)
	}
	if changed {
		_ = s.notif.Notify(ctx, db.NotifyAppChanged,
			fmt.Sprintf(`{"kind":"updated","app_id":"%s","lifecycle_changed":true}`, staged.appID))
	}
	return nil
}

// Compare and restore under the store's app lock. A newer accepted deployment
// or edit owns its settings; a failed older request must leave them intact.
func (s *server) rollbackSourceManifestSettings(ctx context.Context, staged sourceRefManifestStaged, prepare func(state.App) (state.UpdateAppParams, error)) (bool, error) {
	_, err := s.store.UpdateApp(ctx, staged.appID, sourceManifestSettingsParams(staged, prepare))
	if errors.Is(err, state.ErrConflict) {
		return false, nil
	}
	return err == nil, err
}

func sourceManifestSettingsParams(staged sourceRefManifestStaged, prepare func(state.App) (state.UpdateAppParams, error)) state.UpdateAppParams {
	return state.UpdateAppParams{DeploySettingsGuard: &state.DeploySettingsGuard{
		AppID: staged.appID, AccountID: staged.accountID,
		DeploymentID: staged.baselineDeploymentID, MatchDeploymentIDOnly: true,
		Prepare: prepare,
	}}
}

// sourceLifecycleFields projects the manifest fields that
// gregalemanifest.(*Manifest).LifecycleRequest can set.
func sourceLifecycleFields(m state.AppManifest) state.AppManifest {
	var fields state.AppManifest
	copySourceLifecycleFields(&fields, m)
	return fields
}

func copySourceLifecycleFields(dst *state.AppManifest, src state.AppManifest) {
	dst.ExecutionMode = src.ExecutionMode
	dst.RestartPolicy = src.RestartPolicy
	dst.AfterRestore = src.AfterRestore
	dst.BeforeCheckpoint = src.BeforeCheckpoint
	dst.Warmup = src.Warmup
	dst.Pause = src.Pause
	dst.IssueCapture = src.IssueCapture
	dst.Profiling = src.Profiling
	dst.Tracing = src.Tracing
	dst.StartupDeadlineS = src.StartupDeadlineS
	dst.MaxRetries = src.MaxRetries
	dst.RequestTimeoutS = src.RequestTimeoutS
	dst.StopGracePeriodS = src.StopGracePeriodS
	dst.StopSignal = src.StopSignal
	dst.ServiceReplicas = src.ServiceReplicas
	dst.WorkerReplicas = src.WorkerReplicas
}

func sourceRefScalingStoreProblem(err error) *api.Problem {
	if errors.Is(err, state.ErrNotFound) {
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such app")
	}
	return api.ErrCapacity("could not apply manifest scaling policy")
}

func sourceRefRetryPolicyStoreProblem(err error) *api.Problem {
	if errors.Is(err, state.ErrNotFound) {
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such app")
	}
	return api.ErrCapacity("could not apply manifest retry policy")
}

func cloneRetryPolicyJSON(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	return append(json.RawMessage(nil), raw...)
}

func retryPoliciesEqual(left, right json.RawMessage) bool {
	left = bytes.TrimSpace(left)
	right = bytes.TrimSpace(right)
	if len(left) == 0 {
		left = []byte(`{}`)
	}
	if len(right) == 0 {
		right = []byte(`{}`)
	}
	return bytes.Equal(left, right)
}

func cloneScalingPolicy(policy *state.ScalingPolicy) *state.ScalingPolicy {
	if policy == nil {
		return nil
	}
	clone := *policy
	clone.Targets = append([]state.ScalingTarget(nil), policy.Targets...)
	clone.Schedules = append([]state.ScalingSchedule(nil), policy.Schedules...)
	if policy.Target != nil {
		target := *policy.Target
		clone.Target = &target
	}
	return &clone
}

func scalingPoliciesEqual(left, right *state.ScalingPolicy) bool {
	if left == nil || right == nil {
		return left == nil && right == nil
	}
	// Compare every policy field, while treating omitted and empty lists alike.
	leftFields, rightFields := *left, *right
	leftFields.Targets, rightFields.Targets = nil, nil
	leftFields.Schedules, rightFields.Schedules = nil, nil
	return reflect.DeepEqual(leftFields, rightFields) && slices.EqualFunc(left.Targets, right.Targets, scalingTargetsEqual) &&
		slices.Equal(left.Schedules, right.Schedules)
}

// scalingTargetsEqual compares targets with nil and empty labels alike.
func scalingTargetsEqual(a, b state.ScalingTarget) bool {
	return a.Metric == b.Metric && a.Value == b.Value && a.Name == b.Name && maps.Equal(a.Labels, b.Labels)
}

// sourceRefTriggerProblem is sourceRefManifestStoreProblem for creating or
// enabling a trigger, where a conflict means another trigger is in the way.
func sourceRefTriggerProblem(err error, acct state.Account) *api.Problem {
	if problem := triggerinput.StoreProblem(err); problem != nil {
		return problem
	}
	return sourceRefManifestStoreProblem(err, acct, false)
}

func sourceRefManifestStoreProblem(err error, acct state.Account, cron bool) *api.Problem {
	if errors.Is(err, state.ErrDeploymentCronConflict) {
		return api.NewProblem(http.StatusConflict, api.CodeDeploymentCronConflict, "Deployment cron staging changed", "cron configuration changed while preparing this deployment; retry with a new deployment attempt")
	}
	if cron {
		var quota *state.CronQuotaError
		if errors.As(err, &quota) {
			// A manifest reports the count it would reach.
			return acct.NamePlanOwner(api.ErrPlanCronTotal(acct.Plan, string(quota.Scope), quota.Limit, quota.Observed))
		}
	} else {
		var quota *state.TriggerQuotaError
		if errors.As(err, &quota) {
			return api.ErrPlanTriggerQuota(acct.Plan, string(quota.Scope), quota.Limit, quota.Observed)
		}
	}
	if errors.Is(err, state.ErrNotFound) {
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such app")
	}
	return api.ErrCapacity("could not apply manifest trigger")
}

func (s *server) rollbackSourceRefManifest(ctx context.Context, staged sourceRefManifestStaged) error {
	var errs []error
	if err := s.cancelSourceManifestCrons(ctx, staged); err != nil {
		errs = append(errs, err)
	}
	if staged.scalingChanged {
		// apps.scaling_policy is NOT NULL in PostgreSQL. A nil prior
		// policy is the legacy empty-policy projection, so restore it as
		// an explicit zero policy while keeping the operation portable to
		// the in-memory store.
		restore := cloneScalingPolicy(staged.previousScalingPolicy)
		if restore == nil {
			restore = &state.ScalingPolicy{}
		}
		changed, err := s.rollbackSourceManifestSettings(ctx, staged, func(current state.App) (state.UpdateAppParams, error) {
			if !scalingPoliciesEqual(current.ScalingPolicy, staged.appliedScalingPolicy) {
				return state.UpdateAppParams{}, state.ErrConflict
			}
			return state.UpdateAppParams{ScalingPolicy: restore, SetScalingPolicy: true}, nil
		})
		if err != nil {
			errs = append(errs, err)
		} else if changed {
			_ = s.notif.Notify(ctx, db.NotifyAppChanged,
				fmt.Sprintf(`{"kind":"updated","app_id":"%s","scaling_changed":true}`, staged.appID))
		}
	}
	if err := s.rollbackSourceVolumes(ctx, staged); err != nil {
		errs = append(errs, err)
	}
	if err := s.rollbackSourceRefQueueBindings(ctx, staged); err != nil {
		errs = append(errs, err)
	}
	if staged.lifecycleChanged {
		if err := s.rollbackSourceRefLifecycle(ctx, staged); err != nil {
			errs = append(errs, err)
		}
	}
	if staged.retryPolicyChanged {
		restore := cloneRetryPolicyJSON(staged.previousRetryPolicy)
		if len(restore) == 0 {
			restore = json.RawMessage(`{}`)
		}
		restoreBytes := []byte(restore)
		changed, err := s.rollbackSourceManifestSettings(ctx, staged, func(current state.App) (state.UpdateAppParams, error) {
			if !retryPoliciesEqual(current.RetryPolicyJSON, staged.appliedRetryPolicy) {
				return state.UpdateAppParams{}, state.ErrConflict
			}
			return state.UpdateAppParams{RetryPolicyJSON: &restoreBytes, SetRetryPolicy: true}, nil
		})
		if err != nil {
			errs = append(errs, err)
		} else if changed {
			_ = s.notif.Notify(ctx, db.NotifyAppChanged,
				fmt.Sprintf(`{"kind":"updated","app_id":"%s","retry_policy_changed":true}`, staged.appID))
		}
	}
	for i := len(staged.edgeRuleChanges) - 1; i >= 0; i-- {
		if err := s.rollbackSourceRefManifestEdgeRule(ctx, staged.appID, staged.edgeRuleChanges[i]); err != nil {
			errs = append(errs, err)
		}
	}
	for i := len(staged.bindingIDs) - 1; i >= 0; i-- {
		if s.managedPostgresBindings == nil {
			errs = append(errs, managedpostgres.ErrUnavailable)
			continue
		}
		if _, err := s.managedPostgresBindings.Delete(ctx, staged.accountID, staged.bindingIDs[i]); err != nil {
			errs = append(errs, err)
		}
	}
	for i := len(staged.triggerIDs) - 1; i >= 0; i-- {
		if err := s.store.DeleteTrigger(ctx, staged.triggerIDs[i], staged.appID); err != nil {
			errs = append(errs, err)
			continue
		}
		_ = s.notif.Notify(ctx, db.NotifyTriggerChanged, notifyTriggerChangedJSON("deleted", staged.appID, staged.triggerIDs[i]))
	}
	if len(staged.triggerWorkChanges) > 0 {
		if bindings, ok := s.store.(state.TriggerWorkBindingStore); ok {
			for i := len(staged.triggerWorkChanges) - 1; i >= 0; i-- {
				change := staged.triggerWorkChanges[i]
				policy, key, fairness := "", "", ""
				if change.previous != nil {
					policy, key, fairness = change.previous.PolicyName,
						change.previous.KeySelector, change.previous.FairnessSelector
				}
				if _, err := bindings.SetTriggerWorkBinding(ctx, staged.appID, change.triggerID,
					policy, key, fairness); err != nil {
					errs = append(errs, err)
				}
			}
		} else {
			errs = append(errs, errors.New("trigger work bindings unavailable during rollback"))
		}
	}
	if err := s.rollbackSourceRefEventVersions(ctx, staged); err != nil {
		errs = append(errs, err)
	}
	if err := s.rollbackSourceRefEventRetry(ctx, staged); err != nil {
		errs = append(errs, err)
	}
	if len(staged.eventWorkChanges) > 0 {
		if bindings, ok := s.store.(state.EventWorkBindingStore); ok {
			for i := len(staged.eventWorkChanges) - 1; i >= 0; i-- {
				change := staged.eventWorkChanges[i]
				policy, selector, action, fairness := "", "", state.EventWorkInvoke, ""
				if change.previous != nil {
					policy, selector, action, fairness = change.previous.PolicyName,
						change.previous.KeySelector, change.previous.Action, change.previous.FairnessSelector
				}
				if _, err := bindings.SetEventWorkBinding(ctx, staged.appID,
					change.subscriptionID, policy, selector,
					state.EventWorkBindingOptions{Action: action, FairnessSelector: fairness, Ordered: change.previous != nil && change.previous.Ordered}); err != nil {
					errs = append(errs, err)
				}
			}
		} else {
			errs = append(errs, errors.New("event work bindings unavailable during rollback"))
		}
	}
	if len(staged.eventSubscriptionsEnabled) > 0 {
		if reconcile, ok := s.store.(state.EventSubscriptionReconcileStore); ok {
			for _, toggled := range staged.eventSubscriptionsEnabled {
				if err := reconcile.SetEventSubscriptionEnabled(ctx, toggled.id, toggled.accountID, staged.appID, false); err != nil {
					errs = append(errs, err)
				}
			}
		} else {
			errs = append(errs, errors.New("event subscription reconcile unavailable during rollback"))
		}
	}
	if len(staged.eventSubscriptionIDs) > 0 {
		eventStore, ok := s.store.(state.EventSubscriptionStore)
		if !ok {
			errs = append(errs, errors.New("event subscriptions are unavailable during rollback"))
		} else {
			for i := len(staged.eventSubscriptionIDs) - 1; i >= 0; i-- {
				id := staged.eventSubscriptionIDs[i]
				if err := eventStore.DeleteEventSubscription(ctx, id, staged.accountID, staged.appID); err != nil {
					errs = append(errs, err)
					continue
				}
				_ = s.notif.Notify(ctx, db.NotifyEventSubscriptionChanged,
					fmt.Sprintf(`{"kind":"deleted","app_id":"%s","subscription_id":"%s"}`, staged.appID, id))
			}
		}
	}
	if len(staged.workPolicyChanges) > 0 {
		if policies, ok := s.store.(state.AppWorkPolicyStore); ok {
			for i := len(staged.workPolicyChanges) - 1; i >= 0; i-- {
				change := staged.workPolicyChanges[i]
				if change.previous == nil {
					if err := policies.DeleteAppWorkPolicy(ctx, staged.accountID, staged.appID, change.name); err != nil {
						errs = append(errs, err)
					}
				} else if _, err := policies.UpsertAppWorkPolicy(ctx, staged.accountID, staged.appID, *change.previous); err != nil {
					errs = append(errs, err)
				}
			}
		} else {
			errs = append(errs, errors.New("work policies unavailable during rollback"))
		}
	}
	for i := len(staged.cronIDs) - 1; i >= 0; i-- {
		if err := s.store.DeleteCron(ctx, staged.cronIDs[i], staged.appID); err != nil {
			errs = append(errs, err)
			continue
		}
		_ = s.notif.Notify(ctx, db.NotifyCronChanged, `{"kind":"deleted","app_id":"`+staged.appID+`"}`)
	}
	return errors.Join(errs...)
}

// manifestReadinessProbe is gregale.yaml's hosting.readiness_probe, or nil.
func manifestReadinessProbe(manifest *gregalemanifest.Manifest) *api.DeploymentReadinessProbe {
	if manifest == nil || manifest.Hosting == nil {
		return nil
	}
	return manifest.Hosting.ReadinessProbe
}
