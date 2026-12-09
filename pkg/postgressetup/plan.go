// Package postgressetup builds the metadata-only PostgreSQL setup preview used by the CLI and MCP.
package postgressetup

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

const (
	RuntimeKey   = "DATABASE_URL"
	MigrationKey = "MIGRATION_DATABASE_URL"
)

type Options struct {
	Scope, RuntimeKey, Access, Reference string
	Create                               api.CreateManagedPostgresDatabaseRequest
	ExistingOnly, WithMigrations         bool
}

// Read previews a database and the bindings requested for the app's environment.
func Read(ctx context.Context, client Client, app api.AppResponse, options Options) (Plan, error) {
	report := Plan{
		Status: "planned", DryRun: true, App: app.Slug, AppID: app.ID, Scope: options.Scope, Organization: client.Organization,
		Bindings: []Binding{{Key: options.RuntimeKey, Access: options.Access, Action: "create", State: "planned"}},
	}
	if app.ID == "" {
		report.AddIssue("app_identity_unavailable", "Could not identify the app for PostgreSQL setup.")
	}
	if options.WithMigrations {
		report.Bindings = append(report.Bindings, Binding{Key: MigrationKey, Access: "migration", Action: "create", State: "planned"})
		if app.Type == "function" {
			report.AddIssue("release_task_unsupported", "Use a container app for migrations. Function apps cannot run a release command.")
		}
		if options.RuntimeKey == MigrationKey || !slices.Contains([]string{"read_write", "read_only", "session"}, options.Access) {
			report.AddIssue("invalid_runtime_binding", "Use a separate runtime key and read_write, read_only or session access with --with-migrations.")
		}
	}
	if report.HasBlockers() {
		report.Status = "blocked"
		return report, nil
	}
	err := report.plan(ctx, client, app, options)
	if err != nil || report.HasBlockers() {
		report.Status = "blocked"
	}
	return report, err
}

type Plan struct {
	Status         string    `json:"status"`
	DryRun         bool      `json:"dry_run"`
	App            string    `json:"app"`
	AppID          string    `json:"app_id"`
	Scope          string    `json:"scope"`
	Organization   string    `json:"organization,omitempty"`
	DatabaseAction string    `json:"database_action,omitempty"`
	Database       Database  `json:"database"`
	Bindings       []Binding `json:"bindings"`
	Issues         []Issue   `json:"issues,omitempty"`
	DoctorArgv     []string  `json:"doctor_argv,omitempty"`
}

type Database struct {
	ID     string `json:"id,omitempty"`
	Name   string `json:"name"`
	Region string `json:"region,omitempty"`
	State  string `json:"state,omitempty"`
}

type Binding struct {
	Key    string `json:"environment_key"`
	Access string `json:"access"`
	Action string `json:"action"`
	State  string `json:"state"`
	ID     string `json:"id,omitempty"`
}

type Issue struct {
	Code    string `json:"code"`
	Detail  string `json:"detail"`
	Warning bool   `json:"warning,omitempty"`
}

func (r *Plan) plan(ctx context.Context, client Client, app api.AppResponse, options Options) error {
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
	database, found, err := FindDatabase(catalog.Items, options.Reference)
	if err != nil {
		return err
	}
	if found {
		r.DatabaseAction = "reuse"
		r.SetDatabase(database)
		if database.State == "deleting" || database.State == "failed" || database.Hold != "" || database.PlanExcess != "" {
			r.AddIssue("database_unavailable", "The existing database has a hold or cannot become ready. Run postgres doctor to inspect it.")
		}
	} else {
		r.DatabaseAction = "create"
		r.Database = Database{Name: options.Reference, Region: options.Create.Region, State: "planned"}
		if options.ExistingOnly {
			r.AddIssue("database_not_found", "The database selected with --database could not be found.")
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
	r.checkCapabilities(capabilities, options.Create)
	return r.ReadBindings(ctx, client, 0)
}

func (r *Plan) checkCapabilities(capabilities api.ManagedPostgresCapabilities, create api.CreateManagedPostgresDatabaseRequest) {
	if r.DatabaseAction == "create" {
		switch {
		case capabilities.ContractVersion > 0 && !capabilities.ProvisioningEnabled:
			r.AddIssue("provisioning_unavailable", "The current plan or region does not allow database provisioning. Check postgres capabilities.")
		case len(capabilities.PostgresMajors) > 0 && !slices.Contains(capabilities.PostgresMajors, create.PostgresMajor):
			r.AddIssue("postgres_version_unavailable", "The selected region does not offer this PostgreSQL major version.")
		case len(capabilities.ServiceClasses) > 0 && !slices.Contains(capabilities.ServiceClasses, create.ServiceClass):
			r.AddIssue("class_unavailable", "The plan or region does not offer this database class.")
		case len(capabilities.Availability) > 0 && !slices.Contains(capabilities.Availability, create.Availability):
			r.AddIssue("availability_unavailable", "The plan or region does not offer this availability mode.")
		case capabilities.ContractVersion > 0 && create.ScaleToZero != nil && !*create.ScaleToZero && !capabilities.AlwaysOn:
			r.AddIssue("always_on_unavailable", "The plan or region does not offer always-on compute.")
		case capabilities.StorageLimitBytes > 0 && create.StorageLimitBytes > capabilities.StorageLimitBytes:
			r.AddIssue("storage_limit_exceeded", "The requested storage exceeds the plan allowance.")
		case capabilities.RestoreWindowSeconds > 0 && create.RestoreWindowSeconds > capabilities.RestoreWindowSeconds:
			r.AddIssue("restore_window_limit_exceeded", "The requested restore window exceeds the plan allowance.")
		}
	}
	creating := r.DatabaseAction == "create"
	for _, binding := range r.Bindings {
		if creating {
			if err := ValidateCreateAccess(binding.Access, create.ServiceClass); err != nil {
				r.AddIssue("access_unavailable", err.Error())
				continue
			}
		}
		if err := ValidateRegionAccess(capabilities, r.Database.Region, binding.Access, creating); err != nil {
			r.AddIssue("access_unavailable", err.Error())
		}
	}
}

func (r *Plan) ReadBindings(ctx context.Context, client Client, start int) error {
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
		r.Issues = append(r.Issues, Issue{Code: "secret_keys_unverified", Detail: "Could not check existing secret keys. The server checks for key conflicts during apply.", Warning: true})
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
			return postgresdiagnosis.Scope(item.Scope) == r.Scope && item.EnvironmentKey == binding.Key && item.State != "deleted"
		}):
			r.AddIssue("binding_conflict", fmt.Sprintf("%s already has a Postgres binding with a different target or access in this scope.", binding.Key))
		case slices.ContainsFunc(secrets.Secrets, func(s api.AppSecretResponse) bool {
			return s.Key == binding.Key && postgresdiagnosis.Scope(s.Scope) == r.Scope
		}):
			r.AddIssue("secret_key_conflict", fmt.Sprintf("%s is already used by a secret in this scope.", binding.Key))
		}
	}
	return nil
}

func (r *Plan) findBinding(items []api.ManagedPostgresBinding, target Binding) (api.ManagedPostgresBinding, bool) {
	for _, item := range items {
		if item.DatabaseID == r.Database.ID && item.AppID == r.AppID && postgresdiagnosis.Scope(item.Scope) == r.Scope &&
			item.EnvironmentKey == target.Key && item.Access == target.Access && item.State != "deleted" && item.State != "deleting" && item.State != "retiring" {
			return item, true
		}
	}
	return api.ManagedPostgresBinding{}, false
}

func (r *Plan) SetDatabase(database api.ManagedPostgresDatabase) {
	r.Database = Database{ID: database.ID, Name: database.Name, Region: database.Region, State: database.State}
}

func (r *Plan) AddIssue(code, detail string) {
	r.Issues = append(r.Issues, Issue{Code: code, Detail: detail})
}

func (r *Plan) HasBlockers() bool {
	return slices.ContainsFunc(r.Issues, func(issue Issue) bool { return !issue.Warning })
}

func FindDatabase(items []api.ManagedPostgresDatabase, reference string) (api.ManagedPostgresDatabase, bool, error) {
	reference = strings.TrimSpace(reference)
	var match api.ManagedPostgresDatabase
	for _, candidate := range items {
		if candidate.State == "deleted" || (candidate.ID != reference && candidate.Name != reference) {
			continue
		}
		if match.ID != "" && candidate.ID != match.ID {
			return api.ManagedPostgresDatabase{}, false, fmt.Errorf("database reference %q is ambiguous; use its ID", reference)
		}
		match = candidate
	}
	return match, match.ID != "", nil
}

func ValidateCreateAccess(access, serviceClass string) error {
	if access == "replica_only" && serviceClass != "production" {
		return fmt.Errorf("--access replica_only requires --class production when creating a database")
	}
	return nil
}

func ValidateRegionAccess(capabilities api.ManagedPostgresCapabilities, region, access string, creating bool) error {
	if (len(capabilities.CredentialAccess) > 0 || creating && access == "replica_only") && !slices.Contains(capabilities.CredentialAccess, access) {
		return fmt.Errorf("--access %s is not available in region %s. Available modes are %s", access, region, strings.Join(capabilities.CredentialAccess, ", "))
	}
	return nil
}
