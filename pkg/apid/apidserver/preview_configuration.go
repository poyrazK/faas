package apidserver

import (
	"context"
	"errors"
	"fmt"
	"strings"

	githubdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/githubd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/apid/previewconfig"
	"github.com/onebox-faas/faas/pkg/apid/previewdb"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type bridgePreviewConfiguration func(context.Context, state.Account, api.Plan, state.App, *githubdpb.EnqueueBuildRequest) (bool, error)

func (s *server) preparePreviewConfiguration(ctx context.Context, acct state.Account, plan api.Plan, app state.App, req *githubdpb.EnqueueBuildRequest) (bool, error) {
	if req.DeliveryId == "" || app.PreviewOfSlug == "" || app.PreviewPrNumber <= 0 || !api.ValidSourceConfigurationCommit(req.CommitSha) {
		return false, nil
	}
	reader, readable := s.store.(state.PRPreviewEnvironmentReader)
	recorder, writable := s.store.(state.PRPreviewConfigurationStore)
	if !readable || !writable {
		return false, status.Error(codes.Unavailable, "Preview configuration storage is unavailable.")
	}
	env, err := reader.PRPreviewEnvironmentByRoot(ctx, app.ID)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil // A sibling or a legacy preview without a recorded set.
	}
	if err != nil {
		return false, status.Error(codes.Unavailable, "Could not read the preview head.")
	}
	set := env.Set
	if set.Closed || set.CommitSHA != req.CommitSha || set.PRNumber != int(req.PullRequestNumber) ||
		app.PreviewPrState != state.PreviewPrStateOpen || !strings.EqualFold(set.RepoFullName, req.RepoFullName) {
		return false, status.Error(codes.Aborted, "The pull request preview head changed.")
	}
	if len(set.MemberAppIDs) != 1 || set.MemberAppIDs[0] != app.ID || set.BranchFallback != "" {
		return false, nil
	}
	parent, err := s.store.AppBySlug(ctx, app.PreviewOfSlug)
	if err != nil || parent.AccountID != app.AccountID || parent.ID == app.ID || parent.ProjectID != app.ProjectID {
		return false, status.Error(codes.Unavailable, "Could not resolve the preview's production parent.")
	}
	parentSource := parent
	parentSource.RootDir = app.RootDir
	required, secretErr := sourceRequiredSecrets(req.SourcePath, app.RootDir)
	deps, declarationErr := sourcePostgresDependencies(req.SourcePath, parentSource, api.DefaultEnvScope, "production")
	if secretErr == nil && declarationErr == nil && len(required) == 0 && len(deps) == 0 {
		return false, nil
	}

	report := api.PreviewConfigurationReport{CommitSHA: req.CommitSha, Scope: api.PreviewEnvScope,
		Status: api.SourceConfigurationReady, Checks: []api.SourceConfigurationCheck{}}
	if secretErr != nil {
		addPreviewConfigurationCheck(&report, api.SourceConfigurationCheck{Kind: "secret_declaration", Status: "unknown",
			NextAction: "Fix .gregale/required-secrets.json and push a new commit."})
	}
	if declarationErr != nil {
		addPreviewConfigurationCheck(&report, api.SourceConfigurationCheck{Kind: "postgres_declaration", Status: "unknown",
			NextAction: "Fix the managed PostgreSQL declarations in the committed Gregale manifest."})
	}
	if secretErr == nil && declarationErr == nil {
		config, ok := s.store.(previewconfig.Store)
		if !ok {
			return true, status.Error(codes.Unavailable, "Preview configuration synchronization is unavailable.")
		}
		_, syncErr := previewconfig.Sync(ctx, config, parent, app)
		setupErr := s.preparePreviewDatabases(ctx, acct, plan, parent, app)
		s.checkPreviewConfigurationSecrets(ctx, app, parent, required, syncErr, &report)
		s.checkPreviewConfigurationPostgres(ctx, app, parent, deps, setupErr, &report)
	}
	ready := report.Status == api.SourceConfigurationReady
	if ready && ((set.Configuration.Report.CommitSHA == req.CommitSha && set.Configuration.Report.Status == api.SourceConfigurationReady) ||
		len(env.Members) == 1 && env.Members[0].DeploymentID != "") {
		return true, nil
	}
	summary := previewConfigurationSummary(app.Slug, report)
	record := state.PRPreviewConfiguration{Report: report, ParentAppID: parent.ID, DeliveryID: req.DeliveryId}
	setupFailure := summary
	code := codes.FailedPrecondition
	if ready || report.Status == api.PreviewConfigurationProvisioning {
		setupFailure, code = "", codes.Unavailable
	}
	if err := recorder.RecordPRPreviewConfiguration(ctx, acct.ID, set, record, setupFailure); err != nil {
		if errors.Is(err, state.ErrConflict) {
			return true, status.Error(codes.Aborted, "The pull request preview changed before configuration could be recorded.")
		}
		return true, status.Error(codes.Unavailable, "Could not save the preview configuration report.")
	}
	if ready {
		return true, nil
	}
	problem, err := status.New(code, summary).WithDetails(&errdetails.ErrorInfo{
		Reason: "PR_PREVIEW_CONFIGURATION", Domain: "gregale.dev", Metadata: map[string]string{"status": report.Status},
	})
	if err != nil {
		return true, status.Error(code, summary)
	}
	return true, problem.Err()
}

func (s *server) checkPreviewConfigurationSecrets(ctx context.Context, app, parent state.App, required []string, syncErr error, report *api.PreviewConfigurationReport) {
	if len(required) == 0 {
		if syncErr != nil {
			addPreviewConfigurationCheck(report, api.SourceConfigurationCheck{Kind: "secret_metadata", Status: "unknown",
				NextAction: "Retry after preview configuration can be synchronized."})
		}
		return
	}
	secrets, err := s.store.ListAppSecretsInScope(ctx, app.AccountID, app.ID, api.DefaultEnvScope)
	have := make(map[string]bool, len(secrets))
	for _, secret := range secrets {
		have[secret.Key] = true
	}
	for _, key := range required {
		check := api.SourceConfigurationCheck{Kind: "sealed_secret", Key: key, Status: "present"}
		switch {
		case syncErr != nil || err != nil:
			check.Status, check.NextAction = "unknown", "Retry after preview configuration can be synchronized."
		case !have[key]:
			check.Status, check.NextAction = "missing", fmt.Sprintf("Seal a test value for %s using gregale env set --app %s --env pr-preview --from-stdin.", key, parent.Slug)
		}
		addPreviewConfigurationCheck(report, check)
	}
}

func (s *server) checkPreviewConfigurationPostgres(ctx context.Context, app, parent state.App, deps []gregalemanifest.DatabaseDependency, setupErr error, report *api.PreviewConfigurationReport) {
	for _, dep := range deps {
		addPreviewConfigurationCheck(report, s.previewPostgresCheck(ctx, app, parent, dep, setupErr))
	}
	if setupErr != nil && (len(deps) == 0 || report.Status == api.SourceConfigurationReady) {
		check := api.SourceConfigurationCheck{Kind: "managed_postgres", Status: "unknown", NextAction: "Inspect the preview database setup and retry."}
		if errors.Is(setupErr, previewdb.ErrPending) {
			check.Status, check.NextAction = "not_ready", "Wait for the preview database to finish provisioning."
		}
		addPreviewConfigurationCheck(report, check)
	}
}

func (s *server) previewPostgresCheck(ctx context.Context, app, parent state.App, dep gregalemanifest.DatabaseDependency, setupErr error) api.SourceConfigurationCheck {
	check := api.SourceConfigurationCheck{Kind: "managed_postgres", Key: dep.EffectiveEnvironmentKey(), Access: dep.EffectiveAccess(),
		Status: "missing", NextAction: "Enable isolated PR databases for the declared PostgreSQL database and attach it to the parent app with the declared key and access."}
	name := strings.TrimSpace(dep.Database)
	byID := api.ValidDeploymentResponseCheckID(name)
	if !byID && !managedpostgres.ValidName(name) {
		check.Status, check.NextAction = "unknown", "Declare a managed PostgreSQL database name or ID."
		return check
	}
	check.Database = name
	if s.managedPostgres == nil || s.managedPostgresBindings == nil {
		check.Status, check.NextAction = "unknown", "Managed PostgreSQL binding metadata is unavailable."
		return check
	}
	ctx, err := postgresaccess.PersonalContext(ctx, s.store, parent.AccountID)
	if err != nil {
		check.Status, check.NextAction = "unknown", "Retry after the database account can be resolved."
		return check
	}
	var source managedpostgres.Database
	if byID {
		source, err = s.managedPostgres.Get(ctx, parent.AccountID, name)
	} else {
		source, err = s.managedPostgres.FindByName(ctx, parent.AccountID, name)
	}
	if errors.Is(err, managedpostgres.ErrNotFound) {
		return check
	}
	if err != nil {
		check.Status, check.NextAction = "unknown", "Retry after the managed PostgreSQL database metadata is readable."
		return check
	}
	if !source.Preview.IsZero() {
		return check
	}
	env, pr, _ := previewdb.Environment(app)
	copies, err := s.managedPostgres.PreviewDatabases(ctx, app.AccountID, env, pr)
	if err != nil {
		check.Status, check.NextAction = "unknown", "Retry after the isolated preview database metadata is readable."
		return check
	}
	for _, database := range copies {
		if database.Preview.SourceDatabaseID != source.ID {
			continue
		}
		if database.State == managedpostgres.StateProvisioning {
			check.Status, check.NextAction = "not_ready", "Wait for the isolated PostgreSQL database to finish provisioning."
		}
		bindings, err := s.managedPostgresBindings.List(ctx, app.AccountID, database.ID)
		if err != nil {
			check.Status, check.NextAction = "unknown", "Retry after the isolated binding metadata is readable."
			return check
		}
		for _, binding := range bindings {
			if binding.AppID == app.ID && binding.Scope == api.DefaultEnvScope && binding.EnvironmentKey == check.Key && string(binding.Access) == check.Access {
				switch {
				case binding.State == managedpostgres.BindingStateReady && database.State == managedpostgres.StateReady:
					check.Status, check.NextAction = "present", ""
					return check
				case binding.State == managedpostgres.BindingStateProvisioning:
					check.Status, check.NextAction = "not_ready", "Wait for the isolated PostgreSQL binding to finish provisioning."
				}
			}
		}
	}
	if setupErr != nil && !errors.Is(setupErr, previewdb.ErrPending) && check.Status == "missing" {
		check.NextAction = "Inspect the isolated PostgreSQL setup, then retry."
	}
	return check
}

func addPreviewConfigurationCheck(report *api.PreviewConfigurationReport, check api.SourceConfigurationCheck) {
	report.Checks = append(report.Checks, check)
	switch check.Status {
	case "missing":
		report.Status = api.SourceConfigurationBlocked
	case "unknown":
		if report.Status != api.SourceConfigurationBlocked {
			report.Status = api.SourceConfigurationUnknown
		}
	case "not_ready":
		if report.Status == api.SourceConfigurationReady {
			report.Status = api.PreviewConfigurationProvisioning
		}
	}
}

func previewConfigurationSummary(slug string, report api.PreviewConfigurationReport) string {
	parts := []string{"Preview configuration is " + report.Status + " for the pr-preview scope."}
	for _, check := range report.Checks {
		if check.Status == "present" {
			continue
		}
		item := check.Key
		if item == "" {
			item = check.Kind
		}
		line := item + " " + check.Status + ". " + check.NextAction
		if len(strings.Join(parts, " "))+len(line) > 820 {
			parts = append(parts, "See the preview diagnosis for the remaining checks.")
			break
		}
		parts = append(parts, line)
	}
	if report.Status != api.PreviewConfigurationProvisioning {
		parts = append(parts, fmt.Sprintf("Retry after repair with gregale preview retry %s --head %s.", slug, report.CommitSHA))
	}
	return strings.Join(parts, " ")
}
