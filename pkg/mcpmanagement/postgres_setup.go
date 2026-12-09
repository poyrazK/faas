package mcpmanagement

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
	"github.com/onebox-faas/faas/pkg/postgressetup"
)

func (m *management) planPostgresSetup(ctx context.Context, args planPostgresArgs, region, access string) (any, error) {
	if !m.hasCapability(api.ScopeManagedPostgresRead) || !m.hasCapability(api.ScopeManagedPostgresManage) {
		return nil, invalid("capability_required", "PostgreSQL setup requires postgres:read and postgres:manage")
	}
	if err := validateReason(args.App, args.Reason); err != nil {
		return nil, err
	}
	if args.Database != "" && (validateSegment(args.Database, "database") != nil || region != "") {
		return nil, invalid("invalid_argument", "provide an existing database name or ID, or a region for a new database")
	}
	app, env, err := m.appEnvironment(ctx, args.App, args.Project, args.Environment, false)
	if err != nil {
		return nil, err
	}
	if app.ID == "" || app.Slug != args.App || !m.appIDAllowed(app.ID) {
		return nil, invalid("app_access_denied", "app identity is outside consent")
	}
	account, err := m.client.Whoami(ctx)
	if err != nil {
		return nil, err
	}
	if account.ID == "" {
		return nil, invalid("invalid_response", "missing account identity")
	}
	scope := normalizedScope(args.Environment)
	suffix := "-postgres"
	if args.Environment != "" {
		suffix = "-" + args.Environment + suffix
	}
	name := strings.TrimRight(app.Slug[:min(len(app.Slug), 63-len(suffix))], "-") + suffix
	reference := args.Database
	if reference == "" {
		reference = name
	}
	client := postgressetup.Client{Client: m.client, Organization: m.client.ProjectOrganization()}
	setup, err := postgressetup.Read(ctx, client, app, postgressetup.Options{
		Scope: scope, RuntimeKey: postgressetup.RuntimeKey, Access: access, Reference: reference, ExistingOnly: args.Database != "",
		Create: postgresSetupCreateRequest(name, region), WithMigrations: args.WithMigrations,
	})
	if err != nil {
		return nil, err
	}
	if setup.DatabaseAction == "reuse" && args.Database == "" && setup.Bindings[0].ID == "" {
		setup.Status = "blocked"
		setup.AddIssue("database_reuse_requires_selection", "Select the existing database explicitly before attaching it to this environment.")
	}
	if setup.DatabaseAction == "create" && !regionName.MatchString(setup.Database.Region) && !setup.HasBlockers() {
		setup.Status = "blocked"
		setup.AddIssue("region_unavailable", "Gregale could not resolve the placement of the new database.")
	}

	command := []string{"add", "postgres", "--app", app.Slug, "--scope", scope, "--access", access}
	if setup.DatabaseAction == "reuse" {
		command = append(command, "--database", setup.Database.ID)
	} else if args.Database != "" {
		command = append(command, "--database", args.Database)
	} else {
		if setup.Database.Region != "" {
			command = append(command, "--region", setup.Database.Region)
		}
		command = append(command, name)
	}
	if args.WithMigrations {
		command = append(command, "--with-migrations")
	}
	native := &nativeProvision{
		Version: 2, Kind: "postgres", Phase: "planned", ResourceID: setup.Database.ID, BindingID: setup.Bindings[0].ID,
		PostgresSetup: &setup, PostgresBindingIDs: make(map[string]string),
	}
	for _, b := range setup.Bindings {
		if b.ID != "" {
			native.PostgresBindingIDs[b.Key] = b.ID
		}
	}
	return m.savePlan(&releasePlan{
		Action: "provision_postgres", AccountID: account.ID, APIBase: m.opts.APIBase, Profile: m.opts.Profile,
		App: app.Slug, AppID: app.ID, Project: args.Project, ProjectID: env.ProjectID, Scope: scope, EnvironmentID: env.ID,
		Reason: args.Reason, ExpiresAt: time.Now().Add(releasePlanTTL),
		TrafficEffect: "Set up PostgreSQL bindings for the reviewed app and environment. Deploy or restart the app to use runtime credentials.",
		Provision:     &provisionPlan{Kind: "postgres", Command: command, Resumable: m.nativeProvisioning(), Native: native, PostgresSetup: &setup},
	})
}

func postgresSetupCreateRequest(name, region string) api.CreateManagedPostgresDatabaseRequest {
	scaleToZero := true
	return api.CreateManagedPostgresDatabaseRequest{
		Name: name, Region: region, PostgresMajor: api.ManagedPostgresDefaultMajor,
		ServiceClass: "development", Availability: "single_zone", ScaleToZero: &scaleToZero,
	}
}

func (n *nativeProvision) validPostgresSetup(p *releasePlan) bool {
	setup := n.PostgresSetup
	if n.Version != 2 || n.Kind != "postgres" || p.Action != "provision_postgres" ||
		setup.App != p.App || setup.AppID != p.AppID || !postgresSetupScopeMatches(p.Scope, setup.Scope) ||
		len(setup.Bindings) < 1 || len(setup.Bindings) > 2 || setup.Status != "planned" && setup.Status != "blocked" ||
		(n.CreationID != "" && n.CreationID != provisionCreationID(p)) ||
		(n.ResourceID != "" && validateSegment(n.ResourceID, "database") != nil) ||
		(setup.Database.ID != "" && n.ResourceID != setup.Database.ID) {
		return false
	}
	if n.PostgresScope != "" && !postgresSetupScopeMatches(setup.Scope, n.PostgresScope) {
		return false
	}
	if setup.Status == "planned" {
		if !api.ValidManagedPostgresDatabaseName(setup.Database.Name) {
			return false
		}
		switch setup.DatabaseAction {
		case "reuse":
			if setup.Database.ID == "" || n.CreationID != "" {
				return false
			}
		case "create":
			if !regionName.MatchString(setup.Database.Region) || n.ResourceID != "" && n.ResourceID != n.CreationID {
				return false
			}
		default:
			return false
		}
	}
	for i, b := range setup.Bindings {
		if i == 0 && (b.Key != postgressetup.RuntimeKey || !postgresAccess[b.Access]) ||
			i == 1 && (b.Key != postgressetup.MigrationKey || b.Access != "migration") ||
			b.ID != "" && n.PostgresBindingIDs[b.Key] != b.ID {
			return false
		}
	}
	for key, id := range n.PostgresBindingIDs {
		if validateSegment(id, "binding") != nil || !slices.ContainsFunc(setup.Bindings, func(b postgressetup.Binding) bool { return b.Key == key }) {
			return false
		}
	}
	return n.BindingID == n.PostgresBindingIDs[postgressetup.RuntimeKey]
}

func postgresSetupScopeMatches(requested, observed string) bool {
	return observed == requested || requested == "production" && observed == api.DefaultEnvScope
}

func (m *management) guardPostgresSetup(ctx context.Context, p *releasePlan) error {
	setup := p.Provision.Native.PostgresSetup
	if setup.Organization != m.client.ProjectOrganization() ||
		!m.hasCapability(api.ScopeManagedPostgresRead) || !m.hasCapability(api.ScopeManagedPostgresManage) {
		return invalid("capability_required", "PostgreSQL organization or access changed; create a new plan")
	}
	app, env, err := m.appEnvironment(ctx, p.App, p.Project, namedScope(p.Scope), true)
	if err != nil {
		return err
	}
	if app.ID != p.AppID || env.ID != p.EnvironmentID || env.ProjectID != p.ProjectID ||
		len(setup.Bindings) > 1 && app.Type == "function" {
		return invalid("plan_stale", "app or environment changed; create a new plan")
	}
	return nil
}

func (m *management) applyPostgresSetup(ctx context.Context, p *releasePlan) (map[string]any, error) {
	n := p.Provision.Native
	setup := n.PostgresSetup
	if setup.HasBlockers() || setup.Status != "planned" {
		return nil, invalid("plan_stale", "review the setup issues and create a new plan")
	}
	if err := m.guardPostgresSetup(ctx, p); err != nil {
		return nil, err
	}
	client := postgressetup.Client{Client: m.client, Organization: setup.Organization}
	// Recheck all selected keys before creating anything. A binding found after a
	// lost response can be adopted only for the reviewed database and access.
	fresh := *setup
	fresh.Bindings, fresh.Issues = slices.Clone(setup.Bindings), nil
	fresh.Database.ID = n.ResourceID
	if n.PostgresScope != "" {
		fresh.Scope = n.PostgresScope
	}
	if err := fresh.ReadBindings(ctx, client, 0); err != nil {
		return nil, err
	}
	if fresh.HasBlockers() {
		return nil, invalid("plan_stale", "a PostgreSQL binding or secret key conflicts with the reviewed setup")
	}
	for _, b := range fresh.Bindings {
		if id := n.PostgresBindingIDs[b.Key]; id != "" && b.ID != id {
			return nil, invalid("plan_stale", "a reviewed PostgreSQL binding changed")
		}
	}
	database, err := m.preparePostgresSetupDatabase(ctx, p, client)
	if err != nil {
		return nil, err
	}
	bindings := make([]api.ManagedPostgresBinding, 0, len(fresh.Bindings))
	scope := fresh.Scope
	for i := range fresh.Bindings {
		if scope != fresh.Scope {
			fresh.Scope, fresh.Database.ID = scope, database.ID
			if err := fresh.ReadBindings(ctx, client, i); err != nil {
				return nil, err
			}
			if fresh.HasBlockers() {
				return nil, invalid("plan_stale", "a PostgreSQL binding or secret key conflicts with the resolved production scope")
			}
		}
		if err := m.guardPostgresSetup(ctx, p); err != nil {
			return nil, err
		}
		binding, err := m.ensurePostgresSetupBinding(ctx, p, client, fresh.Bindings[i], scope)
		if err != nil {
			return nil, err
		}
		scope = normalizedScope(binding.Scope)
		bindings = append(bindings, binding)
	}
	out := map[string]any{"app_id": p.AppID, "scope": scope, "database": database, "binding": bindings[0], "bindings": bindings, "database_created": n.Created}
	if bindings[0].Access != "migration" {
		out["doctor_argv"] = postgresdiagnosis.DoctorArgv(client.Organization, p.App, scope, database.ID, bindings[0].EnvironmentKey)
	}
	return out, nil
}

func (m *management) preparePostgresSetupDatabase(ctx context.Context, p *releasePlan, client postgressetup.Client) (api.ManagedPostgresDatabase, error) {
	n := p.Provision.Native
	intended := n.PostgresSetup.Database
	var database api.ManagedPostgresDatabase
	if n.ResourceID == "" {
		if err := m.provisionCheckpoint(p, "creating", func(n *nativeProvision) { n.CreationID = provisionCreationID(p) }); err != nil {
			return database, err
		}
		req := postgresSetupCreateRequest(intended.Name, intended.Region)
		req.RequestID = n.CreationID
		d, err := client.CreateManagedPostgresDatabase(provisionStepContext(ctx, p, "create"), req)
		if err != nil {
			return database, err
		}
		if d.ID != n.CreationID || d.Name != intended.Name || d.Region != intended.Region {
			return database, invalid("invalid_response", "created database differs from the reviewed setup")
		}
		if err := m.provisionCheckpoint(p, "waiting_resource", func(n *nativeProvision) { n.ResourceID, n.Created = d.ID, true }); err != nil {
			return database, err
		}
	}
	if err := m.provisionCheckpoint(p, "waiting_resource", nil); err != nil {
		return database, err
	}
	err := waitProvision(ctx, func() (bool, error) {
		d, err := client.GetManagedPostgresDatabase(ctx, n.ResourceID)
		if err != nil {
			return false, err
		}
		if d.ID != n.ResourceID || d.Name != intended.Name || d.Region != intended.Region {
			return false, invalid("plan_stale", "database differs from the reviewed setup")
		}
		if d.Hold != "" || d.PlanExcess != "" {
			return false, invalid("database_unavailable", "the reviewed PostgreSQL database is on hold")
		}
		database = d
		return provisionReady(d.State)
	})
	return database, err
}

func (m *management) ensurePostgresSetupBinding(ctx context.Context, p *releasePlan, client postgressetup.Client, reviewed postgressetup.Binding, scope string) (api.ManagedPostgresBinding, error) {
	n := p.Provision.Native
	var binding api.ManagedPostgresBinding
	matches := func(b api.ManagedPostgresBinding) bool {
		return b.ID != "" && b.AppID == p.AppID && b.DatabaseID == n.ResourceID &&
			b.EnvironmentKey == reviewed.Key && b.Access == reviewed.Access && postgresSetupScopeMatches(scope, normalizedScope(b.Scope))
	}
	id := reviewed.ID
	if pinned := n.PostgresBindingIDs[reviewed.Key]; pinned != "" && pinned != id {
		return binding, invalid("plan_stale", "a reviewed PostgreSQL binding changed")
	}
	if id == "" || reviewed.State == "failed" {
		if err := m.provisionCheckpoint(p, "binding", nil); err != nil {
			return binding, err
		}
		req := api.CreateManagedPostgresBindingRequest{AppID: p.AppID, Scope: scope, EnvironmentKey: reviewed.Key, Access: reviewed.Access}
		b, err := client.CreateManagedPostgresBinding(provisionStepContext(ctx, p, "bind-"+reviewed.Key), n.ResourceID, req)
		if err != nil {
			return binding, err
		}
		if !matches(b) || id != "" && b.ID != id {
			return binding, invalid("invalid_response", "created binding differs from the reviewed setup")
		}
		id, scope = b.ID, normalizedScope(b.Scope)
	}
	if err := m.provisionCheckpoint(p, "waiting_binding", func(n *nativeProvision) {
		if n.PostgresBindingIDs == nil {
			n.PostgresBindingIDs = make(map[string]string)
		}
		n.PostgresScope = scope
		n.PostgresBindingIDs[reviewed.Key] = id
		if reviewed.Key == postgressetup.RuntimeKey {
			n.BindingID = id
		}
	}); err != nil {
		return binding, err
	}
	err := waitProvision(ctx, func() (bool, error) {
		b, err := client.GetManagedPostgresBinding(ctx, id)
		if err != nil {
			return false, err
		}
		if b.ID != id || !matches(b) {
			return false, invalid("plan_stale", fmt.Sprintf("reviewed PostgreSQL binding %s changed", reviewed.Key))
		}
		binding = b
		return provisionReady(b.State)
	})
	return binding, err
}
