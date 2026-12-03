package main

import (
	"context"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// addPostgresCapabilities is the subset of the API client add postgres reads.
type addPostgresCapabilities interface {
	GetManagedPostgresCapabilities(context.Context, string) (api.ManagedPostgresCapabilities, error)
}

// addPostgresUnsupported checks the requested access mode (and, when creating,
// availability) against what the region actually offers, before a database
// is created. Production advertised data_api and high_availability in the
// CLI's choices while its region offered neither. Replica-only creation
// requires explicit support before reserving a database.
func addPostgresUnsupported(ctx context.Context, client addPostgresCapabilities, region, access, availability, serviceClass string, creating bool) error {
	replicaOnlyCreate := creating && access == "replica_only"
	if creating {
		if err := validateAddPostgresCreateAccess(access, serviceClass); err != nil {
			return err
		}
	}
	region = strings.TrimSpace(region)
	if region == "" {
		if replicaOnlyCreate {
			return fmt.Errorf("could not verify --access replica_only for the default region")
		}
		return nil
	}
	capabilities, err := client.GetManagedPostgresCapabilities(ctx, region)
	if err != nil {
		if replicaOnlyCreate {
			return fmt.Errorf("could not verify --access replica_only in region %s: %w", region, err)
		}
		return nil //nolint:nilerr // Preserve the server-side validation fallback for existing modes.
	}
	if err := validateAddPostgresRegionAccess(capabilities, region, access, creating); err != nil {
		return err
	}
	if creating && len(capabilities.Availability) > 0 && !slices.Contains(capabilities.Availability, availability) {
		return fmt.Errorf("--availability %s is not available in region %s; available: %s", availability, region, strings.Join(capabilities.Availability, ", "))
	}
	return nil
}

func validateAddPostgresCreateAccess(access, serviceClass string) error {
	if access == "replica_only" && serviceClass != "production" {
		return fmt.Errorf("--access replica_only requires --class production when creating a database")
	}
	return nil
}

func validateAddPostgresRegionAccess(capabilities api.ManagedPostgresCapabilities, region, access string, creating bool) error {
	if (len(capabilities.CredentialAccess) > 0 || creating && access == "replica_only") && !slices.Contains(capabilities.CredentialAccess, access) {
		return fmt.Errorf("--access %s is not available in region %s. Available modes are %s", access, region, strings.Join(capabilities.CredentialAccess, ", "))
	}
	return nil
}

// defaultPostgresRegion returns region, or the platform's default placement
// when it is empty. Placement is the operator's choice, so commands that
// create a database never ask for a region; --region stays for the day more
// than one is offered. Resolving here keeps the CLI working against servers
// that still require the field. It is best effort: when capabilities cannot
// be read (a postgres:manage key without postgres:read), it returns "" and
// apid fills in the default.
func defaultPostgresRegion(ctx context.Context, client addPostgresCapabilities, region string) string {
	if region = strings.TrimSpace(region); region != "" {
		return region
	}
	capabilities, err := client.GetManagedPostgresCapabilities(ctx, "")
	if err != nil {
		return ""
	}
	return capabilities.Region
}

// printAddPostgresMigrationHint tells a developer who just bound a runtime
// credential how schema changes are applied: the runtime role has no DDL, and
// serving instances never receive migration credentials.
func printAddPostgresMigrationHint(w io.Writer, database, app, appType, scope, access string) {
	if access != "read_write" {
		return
	}
	// A migration credential reaches release tasks only, and a function app
	// cannot run one (no container image; the deploy refuses
	// release.command), so the app-route advice would lead to a dead end.
	if appType == "function" {
		_, _ = fmt.Fprintf(w, "Schema changes need a migration binding run from a release task, which function apps cannot run.\n"+
			"  Run migrations from an app (type: app) in the same project that declares release.command:\n"+
			"  gregale postgres attach %s <app> --scope %s --access migration --env MIGRATION_DATABASE_URL\n", database, scope)
		return
	}
	_, _ = fmt.Fprintf(w, "Schema changes need a migration binding run from a release task:\n  gregale postgres attach %s %s --scope %s --access migration --env MIGRATION_DATABASE_URL\n  then set release.command in gregale.yaml (for example: python migrate.py).\n", database, app, scope)
}
