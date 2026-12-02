package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

const addPostgresMigrationKey = "MIGRATION_DATABASE_URL"

type addPostgresSetupOptions struct {
	scope, runtimeKey, access, reference string
	create                               api.CreateManagedPostgresDatabaseRequest
	existingOnly, withMigrations, dryRun bool
	wait                                 time.Duration
}

type addPostgresSetupReport struct {
	Status         string                    `json:"status"`
	DryRun         bool                      `json:"dry_run"`
	App            string                    `json:"app"`
	AppID          string                    `json:"app_id"`
	Scope          string                    `json:"scope"`
	Organization   string                    `json:"organization,omitempty"`
	DatabaseAction string                    `json:"database_action,omitempty"`
	Database       addPostgresSetupDatabase  `json:"database"`
	Bindings       []addPostgresSetupBinding `json:"bindings"`
	Issues         []addPostgresSetupIssue   `json:"issues,omitempty"`
	DoctorArgv     []string                  `json:"doctor_argv,omitempty"`
}

type addPostgresSetupDatabase struct {
	ID     string `json:"id,omitempty"`
	Name   string `json:"name"`
	Region string `json:"region,omitempty"`
	State  string `json:"state,omitempty"`
}

type addPostgresSetupBinding struct {
	Key    string `json:"environment_key"`
	Access string `json:"access"`
	Action string `json:"action"`
	State  string `json:"state"`
	ID     string `json:"id,omitempty"`
}

type addPostgresSetupIssue struct {
	Code    string `json:"code"`
	Detail  string `json:"detail"`
	Warning bool   `json:"warning,omitempty"`
}

func runAddPostgresSetup(ctx context.Context, client *Client, app api.AppResponse, options addPostgresSetupOptions) int {
	postgres := addPostgresSetupClient{Client: client, org: client.ProjectOrganization()}
	report := addPostgresSetupReport{
		Status: "planned", DryRun: options.dryRun, App: app.Slug, AppID: app.ID, Scope: options.scope, Organization: postgres.org,
		Bindings: []addPostgresSetupBinding{{Key: options.runtimeKey, Access: options.access, Action: "create", State: "planned"}},
	}
	if app.ID == "" {
		return report.stop("blocked", "app_identity_unavailable", "Could not identify the app for PostgreSQL setup.", nil)
	}
	if options.withMigrations {
		report.Bindings = append(report.Bindings, addPostgresSetupBinding{Key: addPostgresMigrationKey, Access: "migration", Action: "create", State: "planned"})
		if app.Type == "function" {
			return report.stop("blocked", "release_task_unsupported", "Use a container app for migrations. Function apps cannot run a release command.", nil)
		}
		if options.runtimeKey == addPostgresMigrationKey || !slices.Contains([]string{"read_write", "read_only", "session"}, options.access) {
			return report.stop("blocked", "invalid_runtime_binding", "Use a separate runtime key and read_write, read_only or session access with --with-migrations.", nil)
		}
	}
	if err := report.plan(ctx, postgres, app, options); err != nil {
		return report.stop("blocked", "preflight_failed", "Could not read the setup metadata.", err)
	}
	if report.hasBlockers() {
		report.Status = "blocked"
		return report.render()
	}
	if options.dryRun {
		return report.render()
	}

	database := api.ManagedPostgresDatabase{ID: report.Database.ID, Name: report.Database.Name, Region: report.Database.Region, State: report.Database.State}
	if report.DatabaseAction == "create" {
		var err error
		options.create.Region = report.Database.Region
		database, err = createAddPostgresDatabase(ctx, postgres, app.Slug, report.Scope, options.runtimeKey, options.create)
		if err != nil {
			return report.stop("incomplete", "database_create_failed", "Could not create the database. Rerun setup to check for existing resources.", err)
		}
		if database.ID == "" || database.Name != options.create.Name {
			return report.stop("incomplete", "database_identity_unavailable", "Could not confirm the created database. Rerun setup to check for existing resources.", nil)
		}
	}
	database, err := waitForManagedPostgresDatabase(ctx, postgres, database, options.wait)
	report.setDatabase(database)
	if err != nil {
		return report.stop("incomplete", "database_not_ready", "Rerun setup to continue waiting for the database.", err)
	}
	for i := range report.Bindings {
		scope := report.Scope
		if err := report.applyBinding(ctx, postgres, i, options.wait); err != nil {
			return report.stop("incomplete", "binding_not_ready", fmt.Sprintf("Could not finish %s. Rerun setup to continue with the same database and bindings.", report.Bindings[i].Key), err)
		}
		if scope != report.Scope && i+1 < len(report.Bindings) {
			if err := report.planBindings(ctx, postgres, i+1); err != nil {
				return report.stop("incomplete", "preflight_failed", "Could not check the remaining binding in the resolved scope. Rerun setup to continue.", err)
			}
			if report.hasBlockers() {
				report.Status = "incomplete"
				return report.render()
			}
		}
	}
	report.Status = "ready"
	return report.render()
}

func (r *addPostgresSetupReport) plan(ctx context.Context, client addPostgresSetupClient, app api.AppResponse, options addPostgresSetupOptions) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if app.ProjectID != "" && r.Scope != api.DefaultEnvScope {
		target, err := client.GetAppInEnvironment(ctx, r.App, r.Scope)
		if err != nil {
			return fmt.Errorf("read project environment: %w", err)
		}
		if target.ID != r.AppID {
			return fmt.Errorf("environment metadata did not identify the selected app")
		}
	}
	catalog, err := client.ListManagedPostgresDatabases(ctx)
	if err != nil {
		return err
	}
	database, found, err := findAddPostgresDatabase(catalog.Items, options.reference)
	if err != nil {
		return err
	}
	if found {
		r.DatabaseAction = "reuse"
		r.setDatabase(database)
		if database.State == "deleting" || database.State == "failed" || database.Hold != "" || database.PlanExcess != "" {
			r.issue("database_unavailable", "The existing database has a hold or cannot become ready. Run postgres doctor to inspect it.")
		}
	} else {
		r.DatabaseAction = "create"
		r.Database = addPostgresSetupDatabase{Name: options.reference, Region: options.create.Region, State: "planned"}
		if options.existingOnly {
			r.issue("database_not_found", "The database selected with --database could not be found.")
			return nil
		}
	}
	capabilities, err := client.GetManagedPostgresCapabilities(ctx, r.Database.Region)
	if err != nil {
		return err
	}
	if r.DatabaseAction == "create" && r.Database.Region == "" {
		r.Database.Region = capabilities.Region
	}
	r.checkCapabilities(capabilities, options.create)
	return r.planBindings(ctx, client, 0)
}

func (r *addPostgresSetupReport) checkCapabilities(capabilities api.ManagedPostgresCapabilities, create api.CreateManagedPostgresDatabaseRequest) {
	if r.DatabaseAction == "create" {
		switch {
		case capabilities.ContractVersion > 0 && !capabilities.ProvisioningEnabled:
			r.issue("provisioning_unavailable", "The current plan or region does not allow database provisioning. Check postgres capabilities.")
		case len(capabilities.PostgresMajors) > 0 && !slices.Contains(capabilities.PostgresMajors, create.PostgresMajor):
			r.issue("postgres_version_unavailable", "The selected region does not offer this PostgreSQL major version.")
		case len(capabilities.ServiceClasses) > 0 && !slices.Contains(capabilities.ServiceClasses, create.ServiceClass):
			r.issue("class_unavailable", "The plan or region does not offer this database class.")
		case len(capabilities.Availability) > 0 && !slices.Contains(capabilities.Availability, create.Availability):
			r.issue("availability_unavailable", "The plan or region does not offer this availability mode.")
		case capabilities.ContractVersion > 0 && !*create.ScaleToZero && !capabilities.AlwaysOn:
			r.issue("always_on_unavailable", "The plan or region does not offer always-on compute.")
		case capabilities.StorageLimitBytes > 0 && create.StorageLimitBytes > capabilities.StorageLimitBytes:
			r.issue("storage_limit_exceeded", "The requested storage exceeds the plan allowance.")
		case capabilities.RestoreWindowSeconds > 0 && create.RestoreWindowSeconds > capabilities.RestoreWindowSeconds:
			r.issue("restore_window_limit_exceeded", "The requested restore window exceeds the plan allowance.")
		}
	}
	creating := r.DatabaseAction == "create"
	for _, binding := range r.Bindings {
		if creating {
			if err := validateAddPostgresCreateAccess(binding.Access, create.ServiceClass); err != nil {
				r.issue("access_unavailable", err.Error())
				continue
			}
		}
		if err := validateAddPostgresRegionAccess(capabilities, r.Database.Region, binding.Access, creating); err != nil {
			r.issue("access_unavailable", err.Error())
		}
	}
}

func (r *addPostgresSetupReport) planBindings(ctx context.Context, client addPostgresSetupClient, start int) error {
	appBindings, err := client.ListAppPostgresBindings(ctx, r.App)
	if err != nil {
		return err
	}
	var databaseBindings []api.ManagedPostgresBinding
	if r.Database.ID != "" {
		list, err := client.ListManagedPostgresBindings(ctx, r.Database.ID)
		if err != nil {
			return err
		}
		databaseBindings = list.Items
	}
	secrets, err := client.ListSecretsWithScope(ctx, r.App, r.Scope)
	if err != nil {
		r.Issues = append(r.Issues, addPostgresSetupIssue{Code: "secret_keys_unverified", Detail: "Could not check existing secret keys. The server checks for key conflicts during apply.", Warning: true})
	}
	// Older project deployments can serve production from the default scope.
	// Scoped secret metadata identifies the effective scope when credentials already exist.
	if r.Scope == "production" && slices.ContainsFunc(secrets.Secrets, func(s api.AppSecretResponse) bool {
		return s.Scope == api.DefaultEnvScope
	}) {
		r.Scope = api.DefaultEnvScope
	}
	for i := start; i < len(r.Bindings); i++ {
		binding := &r.Bindings[i]
		binding.Action, binding.State, binding.ID = "create", "planned", ""
		if existing, ok := r.findBinding(databaseBindings, *binding); ok {
			binding.Action, binding.State, binding.ID = "reuse", existing.State, existing.ID
			continue
		}
		switch {
		case slices.ContainsFunc(appBindings.Items, func(item api.AppPostgresBinding) bool {
			return postgresDoctorScope(item.Scope) == r.Scope && item.EnvironmentKey == binding.Key && item.State != "deleted"
		}):
			r.issue("binding_conflict", fmt.Sprintf("%s already has a Postgres binding with a different target or access in this scope.", binding.Key))
		case slices.ContainsFunc(secrets.Secrets, func(s api.AppSecretResponse) bool {
			return s.Key == binding.Key && postgresDoctorScope(s.Scope) == r.Scope
		}):
			r.issue("secret_key_conflict", fmt.Sprintf("%s is already used by a secret in this scope.", binding.Key))
		}
	}
	return nil
}

func (r *addPostgresSetupReport) findBinding(items []api.ManagedPostgresBinding, target addPostgresSetupBinding) (api.ManagedPostgresBinding, bool) {
	for _, item := range items {
		if item.DatabaseID == r.Database.ID && item.AppID == r.AppID && postgresDoctorScope(item.Scope) == r.Scope &&
			item.EnvironmentKey == target.Key && item.Access == target.Access && item.State != "deleted" && item.State != "deleting" && item.State != "retiring" {
			return item, true
		}
	}
	return api.ManagedPostgresBinding{}, false
}

func (r *addPostgresSetupReport) applyBinding(ctx context.Context, client addPostgresSetupClient, index int, timeout time.Duration) error {
	binding := &r.Bindings[index]
	current := api.ManagedPostgresBinding{ID: binding.ID, State: binding.State}
	if binding.ID == "" || binding.State == "failed" {
		request := api.CreateManagedPostgresBindingRequest{AppID: r.AppID, Scope: r.Scope, EnvironmentKey: binding.Key, Access: binding.Access}
		key := addResourceIdempotencyKey("binding", r.AppID, r.Database.ID, r.Scope, binding.Key, "access", binding.Access)
		var err error
		current, err = client.CreateManagedPostgresBinding(api.ContextWithIdempotencyKey(ctx, key), r.Database.ID, request)
		if err != nil {
			var adopted bool
			current, adopted = adoptPostgresBindingAfterUncertainError(ctx, client, err, r.Database.ID, r.AppID, r.Scope, binding.Key)
			if !adopted || current.Access != binding.Access || current.DatabaseID != r.Database.ID {
				return err
			}
		}
		if current.ID == "" || current.DatabaseID != r.Database.ID || current.AppID != r.AppID ||
			current.EnvironmentKey != binding.Key || current.Access != binding.Access {
			return fmt.Errorf("binding response did not identify the requested target")
		}
		if postgresDoctorScope(current.Scope) != r.Scope {
			if index != 0 || r.Scope != "production" || current.Scope != api.DefaultEnvScope {
				return fmt.Errorf("binding response returned an unexpected environment scope")
			}
			r.Scope = current.Scope
		}
	}
	binding.ID, binding.State = current.ID, current.State
	current, err := waitForManagedPostgresBinding(ctx, client, current, timeout)
	binding.State = current.State
	return err
}

func (r *addPostgresSetupReport) setDatabase(database api.ManagedPostgresDatabase) {
	r.Database = addPostgresSetupDatabase{ID: database.ID, Name: database.Name, Region: database.Region, State: database.State}
}

func (r *addPostgresSetupReport) issue(code, detail string) {
	r.Issues = append(r.Issues, addPostgresSetupIssue{Code: code, Detail: detail})
}

func (r *addPostgresSetupReport) hasBlockers() bool {
	return slices.ContainsFunc(r.Issues, func(issue addPostgresSetupIssue) bool { return !issue.Warning })
}

func (r *addPostgresSetupReport) stop(status, code, detail string, err error) int {
	r.Status = status
	var problem *api.APIError
	if errors.As(err, &problem) && problem.Problem.Code != "" {
		code = problem.Problem.Code
	}
	r.issue(code, detail)
	return r.render()
}

func (r *addPostgresSetupReport) render() int {
	if !r.DryRun && r.Database.ID != "" && r.Bindings[0].Access != "migration" {
		r.DoctorArgv = postgresdiagnosis.DoctorArgv(r.Organization, r.App, r.Scope, r.Database.ID, r.Bindings[0].Key)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(r)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "PostgreSQL setup for %s in %s [%s]\n", r.App, r.Scope, r.Status)
		_, _ = fmt.Fprintf(osStdout, "  Database %s in %s (%s %s)\n", r.Database.Name, r.Database.Region, r.DatabaseAction, r.Database.State)
		for _, binding := range r.Bindings {
			_, _ = fmt.Fprintf(osStdout, "  %s %s (%s, %s)\n", binding.Action, binding.Key, binding.Access, binding.State)
		}
		for _, issue := range r.Issues {
			_, _ = fmt.Fprintf(osStdout, "  %s (%s)\n", issue.Detail, issue.Code)
		}
		if r.Status == "ready" {
			_, _ = fmt.Fprintln(osStdout, "Run schema changes through the app's release command using MIGRATION_DATABASE_URL.")
		}
		if len(r.DoctorArgv) > 0 {
			argv := slices.Clone(r.DoctorArgv)
			for i, arg := range argv {
				argv[i] = quoteCLIArg(arg)
			}
			_, _ = fmt.Fprintf(osStdout, "  %s\n", strings.Join(argv, " "))
		}
	}
	if r.Status == "ready" || r.Status == "planned" {
		return 0
	}
	return 1
}

// The same setup uses the existing personal and organization Postgres routes.
type addPostgresSetupClient struct {
	*Client
	org string
}

func (c addPostgresSetupClient) ListManagedPostgresDatabases(ctx context.Context) (api.ManagedPostgresDatabaseList, error) {
	if c.org != "" {
		return c.ListOrgManagedPostgresDatabases(ctx, c.org)
	}
	return c.Client.ListManagedPostgresDatabases(ctx)
}

func (c addPostgresSetupClient) GetManagedPostgresCapabilities(ctx context.Context, region string) (api.ManagedPostgresCapabilities, error) {
	if c.org != "" {
		return c.GetOrgManagedPostgresCapabilities(ctx, c.org, region)
	}
	return c.Client.GetManagedPostgresCapabilities(ctx, region)
}

func (c addPostgresSetupClient) CreateManagedPostgresDatabase(ctx context.Context, request api.CreateManagedPostgresDatabaseRequest) (api.ManagedPostgresDatabase, error) {
	if c.org != "" {
		return c.CreateOrgManagedPostgresDatabase(ctx, c.org, request)
	}
	return c.Client.CreateManagedPostgresDatabase(ctx, request)
}

func (c addPostgresSetupClient) GetManagedPostgresDatabase(ctx context.Context, id string) (api.ManagedPostgresDatabase, error) {
	if c.org != "" {
		return c.GetOrgManagedPostgresDatabase(ctx, c.org, id)
	}
	return c.Client.GetManagedPostgresDatabase(ctx, id)
}

func (c addPostgresSetupClient) ListManagedPostgresBindings(ctx context.Context, id string) (api.ManagedPostgresBindingList, error) {
	if c.org != "" {
		return c.ListOrgManagedPostgresBindings(ctx, c.org, id)
	}
	return c.Client.ListManagedPostgresBindings(ctx, id)
}

func (c addPostgresSetupClient) CreateManagedPostgresBinding(ctx context.Context, id string, request api.CreateManagedPostgresBindingRequest) (api.ManagedPostgresBinding, error) {
	if c.org != "" {
		return c.CreateOrgManagedPostgresBinding(ctx, c.org, id, request)
	}
	return c.Client.CreateManagedPostgresBinding(ctx, id, request)
}

func (c addPostgresSetupClient) GetManagedPostgresBinding(ctx context.Context, id string) (api.ManagedPostgresBinding, error) {
	if c.org != "" {
		return c.GetOrgManagedPostgresBinding(ctx, c.org, id)
	}
	return c.Client.GetManagedPostgresBinding(ctx, id)
}
