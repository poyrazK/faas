package apidserver

import (
	"context"
	"io"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidsource"
	"github.com/onebox-faas/faas/pkg/apid/projectsetup"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/markers"
	"github.com/onebox-faas/faas/pkg/state"
)

const requiredSecretsDeclaration = ".gregale/required-secrets.json"

func sourceConfigurationReport(app state.App, commit string) api.SourceConfigurationPreflight {
	return api.SourceConfigurationPreflight{
		AppID: app.ID, App: app.Slug, CommitSHA: commit, Scope: api.DefaultEnvScope,
		Status: api.SourceConfigurationReady, Checks: []api.SourceConfigurationCheck{},
	}
}

// The report is computed from a bounded archive of the authenticated commit.
// The review's archive is temporary. The stage request checks the archive it
// will actually enqueue and reads the current environment again.
func (s *server) reviewSourceConfiguration(ctx context.Context, acct state.Account, app state.App, review api.SourceReviewResponse) api.SourceConfigurationPreflight {
	report := sourceConfigurationReport(app, review.CommitSHA)
	sourceUnavailable := api.SourceConfigurationCheck{Kind: "source", Status: api.SourceConfigurationUnknown,
		NextAction: "Check the GitHub installation's access to this commit and retry."}
	limits := api.MustLimitsFor(acct.Plan)
	maxBytes := int64(limits.SourceTarballMaxMB) * 1024 * 1024
	stream, problem := s.streamSourceTarball(ctx, acct.ID, review.InstallationID, review.Repo, review.CommitSHA, maxBytes)
	if problem != nil {
		addConfigurationCheck(&report, sourceUnavailable)
		return report
	}
	archive, bytes, problem := validateAndSpool(io.LimitReader(stream.Body, maxBytes+1), limits)
	closeErr := stream.Body.Close()
	if archive != "" {
		defer func() { _ = os.Remove(archive) }()
	}
	if problem != nil || closeErr != nil || stream.Stats == nil || stream.Stats.Truncated || stream.Stats.Err != nil ||
		stream.Stats.ResolvedCommitSHA != review.CommitSHA || stream.Stats.BytesStreamed != bytes {
		addConfigurationCheck(&report, sourceUnavailable)
		return report
	}
	return s.checkSourceConfiguration(ctx, app, review.CommitSHA, archive)
}

func (s *server) checkSourceConfiguration(ctx context.Context, app state.App, commit, archive string) api.SourceConfigurationPreflight {
	report := sourceConfigurationReport(app, commit)
	required, err := sourceRequiredSecrets(archive, app.RootDir)
	if err != nil {
		addConfigurationCheck(&report, api.SourceConfigurationCheck{Kind: "secret_declaration", Status: api.SourceConfigurationUnknown,
			NextAction: "Fix .gregale/required-secrets.json in the selected source and retry."})
	} else if len(required) > 0 {
		s.checkSourceSecrets(ctx, app, required, &report)
	}
	// Reviewed source keeps the target's settings. A file-backed build
	// only consumes them if this archive selects the Docker pipeline.
	options := inlineSourceBuild(app)
	if options == nil && app.Manifest.ProjectImage == "" && app.Type != state.AppTypeFunction && len(app.Manifest.DockerfileBuild.SecretNames()) > 0 {
		profile, err := frameworkprofile.AnalyzeTarballAtRoot(archive, app.RootDir)
		if err != nil {
			addConfigurationCheck(&report, api.SourceConfigurationCheck{Kind: "source", Status: api.SourceConfigurationUnknown,
				NextAction: "Check the build files in the selected source and retry."})
		} else if fw, _ := frameworkprofile.BuildFramework(profile.Framework); fw == markers.FrameworkDocker {
			options = profile.EffectiveDockerfileBuild(app.Manifest.DockerfileBuild)
		}
	}
	for _, check := range apidsource.BuildSecretChecks(ctx, s.store, app, report.Scope, options) {
		addConfigurationCheck(&report, check)
	}
	dependencies, err := sourcePostgresDependencies(archive, app, api.DefaultEnvScope)
	if err != nil {
		addConfigurationCheck(&report, api.SourceConfigurationCheck{Kind: "postgres_declaration", Status: api.SourceConfigurationUnknown,
			NextAction: "Fix the database declarations in gregale.yaml, gregale.yml, or gregale.toml and retry."})
	} else if len(dependencies) > 0 {
		s.checkSourcePostgres(ctx, app, dependencies, &report)
	}
	return report
}

func sourceRequiredSecrets(archive, root string) ([]string, error) {
	data, _, exists, err := readSourceRefArchiveFile(archive, root, []string{requiredSecretsDeclaration}, 65536, "required secrets", true)
	if err != nil || !exists {
		return nil, err
	}
	return projectsetup.ParseRequiredNames(data)
}

func sourcePostgresDependencies(archive string, app state.App, scopes ...string) ([]gregalemanifest.DatabaseDependency, error) {
	data, name, found, err := readSourceRefArchiveFile(archive, app.RootDir, []string{"gregale.yaml", "gregale.yml", "gregale.toml"},
		sourceRefManifestMaxBytes, "manifest", true)
	if err != nil || !found {
		return nil, err
	}
	var manifest *gregalemanifest.Manifest
	if strings.HasSuffix(name, ".toml") {
		manifest, err = gregalemanifest.ParseTOMLBytes(data)
	} else {
		manifest, err = gregalemanifest.ParseBytes(data)
	}
	if err != nil || manifest == nil {
		return nil, err
	}
	var dependencies []gregalemanifest.DatabaseDependency
	for _, dependency := range manifest.Databases {
		if (dependency.App == "" || dependency.App == app.Slug) && slices.Contains(scopes, dependency.EffectiveScope()) {
			dependencies = append(dependencies, dependency)
		}
	}
	return dependencies, nil
}

func (s *server) checkSourceSecrets(ctx context.Context, app state.App, required []string, report *api.SourceConfigurationPreflight) {
	secrets, err := s.store.ListAppSecretsInScope(ctx, app.AccountID, app.ID, report.Scope)
	present := make(map[string]bool, len(secrets))
	for _, secret := range secrets {
		present[secret.Key] = true
	}
	for _, key := range required {
		check := api.SourceConfigurationCheck{Kind: "sealed_secret", Key: key, Status: "present"}
		switch {
		case err != nil:
			check.Status, check.NextAction = api.SourceConfigurationUnknown, "Retry after the target's secret metadata is readable."
		case !present[key]:
			check.Status, check.NextAction = "missing", "Set this sealed secret for the target app and scope with gregale env set."
		}
		addConfigurationCheck(report, check)
	}
}

func (s *server) checkSourcePostgres(ctx context.Context, app state.App, dependencies []gregalemanifest.DatabaseDependency, report *api.SourceConfigurationPreflight) {
	var bindings []managedpostgres.AppBindingInventory
	err := managedpostgres.ErrUnavailable
	if s.managedPostgresBindings != nil {
		bindings, err = s.managedPostgresBindings.ListForApp(ctx, app.AccountID, app.ID, report.Scope)
	}
	if err != nil {
		bindings = nil
	}
	for _, dependency := range dependencies {
		database := strings.TrimSpace(dependency.Database)
		byID := api.ValidDeploymentResponseCheckID(database)
		check := api.SourceConfigurationCheck{Kind: "managed_postgres", Key: dependency.EffectiveEnvironmentKey(),
			Access: dependency.EffectiveAccess(), Status: "missing",
			NextAction: "Use gregale postgres attach to bind the database with the declared scope, key, and access."}
		if !byID && !managedpostgres.ValidName(database) {
			check.Status, check.NextAction = api.SourceConfigurationUnknown, "Declare a managed PostgreSQL database name or ID."
			addConfigurationCheck(report, check)
			continue
		}
		check.Database = database
		if err != nil {
			check.Status, check.NextAction = api.SourceConfigurationUnknown, "Retry after the managed PostgreSQL binding inventory is readable."
		}
		for _, binding := range bindings {
			if binding.Scope != report.Scope || binding.EnvironmentKey != check.Key || binding.Access != check.Access {
				continue
			}
			if byID {
				observed, lookupErr := s.managedPostgresBindings.Get(ctx, app.AccountID, binding.BindingID)
				if lookupErr != nil || observed.AppID != app.ID || observed.Scope != report.Scope ||
					observed.EnvironmentKey != check.Key || string(observed.Access) != check.Access || string(observed.State) != binding.State {
					check.Status, check.NextAction = api.SourceConfigurationUnknown, "Retry after the PostgreSQL binding metadata is readable."
					continue
				}
				if observed.DatabaseID != database {
					continue
				}
			} else if binding.DatabaseName != database {
				continue
			}
			check.Status, check.NextAction = "not_ready", "Wait for the matching PostgreSQL binding to finish provisioning or inspect its state."
			if binding.State == string(managedpostgres.BindingStateReady) {
				check.Status, check.NextAction = "present", ""
				break
			}
		}
		addConfigurationCheck(report, check)
	}
}

func addConfigurationCheck(report *api.SourceConfigurationPreflight, check api.SourceConfigurationCheck) {
	report.Checks = append(report.Checks, check)
	switch check.Status {
	case "missing", "not_ready":
		report.Status = api.SourceConfigurationBlocked
	case api.SourceConfigurationUnknown:
		if report.Status == api.SourceConfigurationReady {
			report.Status = api.SourceConfigurationUnknown
		}
	}
}

func sourceConfigurationProblem(report api.SourceConfigurationPreflight) *api.Problem {
	p := api.NewProblem(http.StatusConflict, "source_configuration_blocked", "Release configuration is incomplete",
		"Resolve the configuration checks for this commit before staging it.")
	if report.Status == api.SourceConfigurationUnknown {
		p = api.NewProblem(http.StatusServiceUnavailable, "source_configuration_unknown", "Could not check release configuration",
			"Retry the configuration check for the same commit.")
	}
	p.ConfigurationPreflight = &report
	return p
}
